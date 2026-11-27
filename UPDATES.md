# UPDATES.md — Sistema de actualizaciones de Go2Drive

> **Estado:** diseño aprobado, **sin implementar**. Este documento es la fuente de verdad para la próxima sesión de trabajo.
> **Rama:** `Update-functionality` · **Base:** `0.1.0` · **Actualizado:** 2026-11-27
> **Alcance:** cómo una instalación existente detecta, descarga, verifica e instala un release nuevo sin reinstalar, sin UAC y sin tocar el registro.

---

## 1. Objetivo

Que una instalación existente de Go2Drive:

1. Detecte que hay una versión estable nueva.
2. Descargue el `.exe` de release.
3. Verifique integridad y autenticidad.
4. Lo reemplace **en la misma ruta** (sin reinstalar, sin UAC, sin tocar el registro).
5. Se relance sola.

Y que el release lo genere un pipeline reproducible cuando el agente y el desarrollador lo hayan probado.

---

## 2. Decisión de arquitectura

**Usar el updater nativo de Wails v3.1.0** (`app.Updater`, paquete `github.com/wailsapp/wails/v3/pkg/updater`), que ya está en la versión pinneada del proyecto. **No** escribir un updater propio ni usar MSIX/NSIS como mecanismo de actualización.

### Por qué

- El helper de swap es **el mismo binario** re-ejecutado con variables de entorno (no agrega un `.exe` auxiliar).
- Windows no permite borrar un `.exe` en ejecución pero **sí renombrarlo**: el helper espera que el padre termine, renombra el exe actual a `.old`, mueve el nuevo a la ruta original y relanza. Si algo falla, revierte.
- Verifica SHA-256 en streaming y opcionalmente Ed25519 con clave pinneada (fail-closed).
- El staging se crea **al lado del ejecutable**, así el swap es un rename en el mismo volumen.
- Ya trae tests de: archivo bloqueado por el kernel, timeout del padre, rollback, payload inválido y staging huérfano.
- Al reemplazar en la misma ruta, toda la integración HKCU sigue válida: Run key, menú contextual, SendTo, ProgIDs, `App Paths` y `RegisteredApplications` apuntan a `os.Executable()`.

### Por qué NO las alternativas

| Alternativa | Motivo para descartarla |
| --- | --- |
| MSIX / App Installer | Instala en `WindowsApps` (read-only), virtualiza `HKCU` y rompe asociaciones/SendTo/AUMID. |
| NSIS silencioso | Segundo binario, scopes con UAC (`machine`), otro updater que reinicia la app. |
| Updater casero | ~500 líneas de casos borde ya resueltos por Wails. |
| `winget` / Chocolatey | Sirven para instalar, no para actualizar desde la bandeja. |

---

## 3. Restricción crítica de este repo: orden del mutex

`application.New` llama a `updater.HandleHelperMode()` internamente, pero `main.go` adquiere el mutex de instancia única **antes**:

```go
handled, minimized, err := cli.HandleEarlyExit(os.Args[1:])
mutex, err := win32.AcquireSingleInstanceMutex(win32.SingleInstanceMutexName) // ← problema
```

El helper arranca mientras el daemon padre todavía vive; si llega hasta el mutex, recibe `ErrAlreadyRunning`, manda `CmdShowConfig` y sale. El `Restart` espera 30 s el "ready", falla y la app queda abierta sin actualizar.

### Solución obligatoria

Llamar al helper mode como **primera operación** de `main()`, antes del parseo CLI y del mutex:

```go
func main() {
    // El updater re-ejecuta este binario como helper para hacer el swap.
    // Debe correr antes de adquirir el mutex de instancia única.
    updater.HandleHelperMode() // no-op en arranque normal

    handled, minimized, err := cli.HandleEarlyExit(os.Args[1:])
    // ...
}
```

Esta regla también está anotada en [`AGENTS.md`](AGENTS.md) (§2.7) para que no se rompa en un refactor.

---

## 4. Distribución del feed

### Bloqueante detectado

El repositorio es privado:

```text
origin  https://gitlab.com/bramarcor/go2drive.git
curl -I .../-/raw/releases/v0.1.0/SHA256SUMS.txt  →  302 a /users/sign_in
```

Por lo tanto la rama `releases` de GitLab **no sirve para descargas anónimas**. Tampoco conviene meter 26 MB por versión en la historia de Git.

### Opciones

1. **GitHub Releases público (recomendado para empezar)**
   - Repo público `go2drive-releases` (solo binarios y metadatos) o un espejo público.
   - Assets por release: `go2drive-windows-amd64.exe`, `SHA256SUMS.txt`, `stable.json`, `stable.json.sig`.
   - URL estable del feed (sin API y sin rate limit):
     `https://github.com/<owner>/go2drive-releases/releases/latest/download/stable.json`
   - El manifest puede usar una URL relativa al asset hermano.
2. **Cloudflare R2 / S3 + dominio propio** (a largo plazo)
   - `https://dl.go2drive.app/stable.json`, `stable.json.sig`, `go2drive-0.2.0.exe`.
   - Costo casi cero, control total del orden de publicación, sin límites de API.
3. **GitLab público + Package Registry**: descartado; requiere token y no se puede embeber un PAT en el binario.

La confianza no depende del hosting: depende de la firma del manifest.

---

## 5. Manifest y firma

### 5.1 Formato (protocolo Wails, `schemaVersion: 1`)

```json
{
  "schemaVersion": 1,
  "version": "0.2.0",
  "channel": "stable",
  "name": "Go2Drive 0.2.0",
  "notes": "### Cambios\n- ...",
  "publishedAt": "2026-12-01T12:00:00Z",
  "artifacts": [
    {
      "platform": "windows",
      "arch": "amd64",
      "url": "go2drive-windows-amd64.exe",
      "filename": "go2drive.exe",
      "size": 27123456,
      "digestAlgo": "sha256",
      "digest": "<base64 de los 32 bytes del SHA-256>",
      "signatureAlgo": "ed25519",
      "signature": "<base64 de la firma>"
    }
  ]
}
```

Notas del provider `providers/endpoint` de Wails:

- `url` puede ser relativa y se resuelve contra la URL del manifest.
- `platform` acepta `windows` (y alias `win`, `win32`, `win64`); `arch` acepta `amd64` (y `x86_64`, `x64`).
- `digest` y `signature` son base64 (padded o raw).
- Si se configura `Config.PublicKey`, la firma es **obligatoria** (fail-closed).

### 5.2 El problema de firmar solo el digest

La firma Ed25519 de Wails se verifica sobre **los bytes del digest**, no sobre el manifest. El `version`, la `url` y las `notes` quedan sin autenticar: un atacante que pueda modificar el feed podría poner `version: 99.0.0` y apuntar a un `.exe` viejo que **sí** tiene firma válida (downgrade).

### 5.3 Recomendación: provider propio con manifest firmado

Crear `internal/update/feed` (~100 líneas) que:

1. Descargue `stable.json` y `stable.json.sig` (firma detached).
2. Verifique Ed25519 sobre los **bytes exactos** del manifest con la clave pública embebida.
3. Recién entonces parsee y compare versión (semver).
4. Devuelva `updater.Release` con `Verification{DigestAlgo: "sha256", Digest: ...}` y **sin** `Signature` (para no activar el fail-closed de `Config.PublicKey`).
5. Implemente `Download` con `context`, progress callback y resolución de URL relativa.

Así se autentican versión, URL, tamaño, digest y notas en una sola firma.

- Clave privada: **fuera del repo**, en el gestor de secretos del desarrollador o variable protegida de CI.
- Clave pública: commiteada en `internal/update/pubkey.go`.
- Alternativa rápida (menos segura): `providers/endpoint` + `Config.PublicKey` firmando solo el digest.

---

## 6. Integración en la app

### 6.1 `main.go`

Después de `application.New(...)` y antes de `app.Run()`:

```go
if err := app.Updater.Init(updater.Config{
    CurrentVersion: version.Version,
    Providers:      []updater.Provider{feed.New(feedURL, update.PublicKey)},
    CheckInterval:  6 * time.Hour, // ajustable
    Window:         updater.WindowNone,
}); err != nil {
    logger.Warn("updater init failed", "error", err)
}
```

- `WindowNone` evita la ventana en inglés de Wails; la UI es propia.
- El primer chequeo se dispara a los ~20 s en una goroutine (el loop periódico recién dispara al intervalo).
- Nunca bloquear el arranque ni el fast-path CLI por el chequeo.

### 6.2 `internal/update/`

| Archivo | Responsabilidad |
| --- | --- |
| `feed.go` | Provider `updater.Provider` + verificación del manifest. |
| `pubkey.go` | Clave pública Ed25519 embebida. |
| `state.go` | `update-state.json` (último chequeo, versión omitida, versión staged) con escritura atómica. |
| `writable_windows.go` | Comprobar si el directorio del `.exe` es escribible (fallback a descarga manual). |
| `*_test.go` | Manifest válido/inválido, firma rota, versión vieja, URL relativa, archivo no escribible. |

`internal/update` debe ser independiente de Wails/Windows en su lógica de feed para poder testearse en cualquier SO.

### 6.3 `internal/ui/service.go`

Métodos nuevos (el servicio ya se registra con `application.NewService`):

- `GetUpdateState()` → versión actual, estado, release disponible, progreso, errores, `canSelfUpdate`.
- `CheckForUpdates()` → `app.Updater.Check(ctx)`.
- `DownloadUpdate()` → `app.Updater.DownloadAndInstall(ctx)`.
- `InstallUpdate()` → `app.Updater.Restart(ctx)` (con chequeo previo de cola ocupada).
- `OpenManualDownload()` → abre la página de release cuando no se puede autoactualizar.

Eventos: re-emitir `wails:updater:*` como eventos propios (`update:state`, `update:progress`, `update:error`) o exponer los de Wails directamente al frontend.

### 6.4 Frontend

- Nueva tarjeta **Actualizaciones** en la pestaña **Sistema** (`frontend/index.html`).
- Lógica en `frontend/src/main.ts` (vanilla TS, sin framework).
- Estados: al día / chequeando / disponible (notas + tamaño) / descargando (progreso) / lista para reiniciar / error / no se puede autoactualizar.
- Botones: “Buscar actualizaciones”, “Descargar”, “Reiniciar y actualizar”, “Más tarde”, “Descargar manualmente”.
- Tray: ítem dinámico “Actualizar a vX.Y.Z…” solo cuando hay update lista (`internal/tray/tray.go`).
- Toast una sola vez por versión (`internal/notify`).

### 6.5 Configuración

Agregar a `internal/config/config.go` con default `true` (el `Load` parte de `DefaultConfig()` y hace unmarshal encima, así los `config.json` viejos heredan el default):

- `auto_check_updates` (default `true`)
- `update_channel` (default `"stable"`)

El “skip version” persistente va en `update-state.json`, no en `config.json` (el `SkipVersion` de Wails es solo en memoria).

### 6.6 CLI

En `internal/cli/cli.go` (fast-path, sin Wails):

- `--version`: imprime `version.Version` y sale 0.
- `--self-test`: abre config/SQLite/pipe en un directorio temporal y sale 0 sin UI (usado por el release gate).

El helper del updater **no** usa flags: se identifica por variables `WAILS_UPDATER_HELPER*`, por eso no hay que agregar un modo CLI.

---

## 7. Flujo completo

1. Arranque: `updater.HandleHelperMode()` → mutex → init normal.
2. `app.Updater.Init(...)`.
3. Chequeo inicial ~20 s + cada 6 h.
4. Si hay versión nueva: `CheckAndInstall` descarga a `wails-update-*` al lado del exe, verifica y queda en `StateReady`. **No reemplaza nada.**
5. Aviso: UI + tray + toast (una vez por versión).
6. El usuario pulsa “Reiniciar y actualizar” → `Restart` → helper → `app.Quit()` → swap → relanzamiento.
7. Si el swap falla: rollback al exe original y mensaje con la ruta del log (`%TEMP%\wails-update-<pid>.log`).

### Casos borde a cubrir

- **Directorio no escribible** (`Program Files`): detectar antes de ofrecer el botón; mostrar descarga manual. No intentar elevar.
- **Cola ocupada**: `Queue.Close()` cancela la subida en curso. Exponer `Queue.Busy()` y confirmar o esperar antes de reiniciar.
- **Relaunch sin `--minimized`**: el helper relanza `go2drive.exe` sin argumentos; si el usuario no está logueado puede abrir el login. Aceptable, documentarlo.
- **Antivirus / archivo bloqueado**: el helper reintenta y hace rollback.
- **Sin Authenticode**: el auto-update no lleva Mark-of-the-Web, así que no dispara SmartScreen, pero Defender/AV puede desconfiar; las descargas manuales sí muestran SmartScreen. Deuda pendiente para distribución pública.
- **Multi-usuario**: cada usuario tiene su `%LOCALAPPDATA%`; el exe puede ser compartido. Si está en una ruta de otro usuario sin permiso de escritura, cae en el caso “no escribible”.
- **Bootstrap**: los equipos con `0.1.0` no tienen updater; la primera actualización a `0.2.0` es manual, una sola vez.

---

## 8. Pipeline de release (agente + desarrollador)

Hoy no hay CI (no existe `.gitlab-ci.yml`). Separar **preparar** de **publicar**.

### 8.1 Agente — `task release:prepare VERSION=0.2.0`

1. Exigir worktree limpio, rama `main`, tag inexistente.
2. `task version:check`: verificar coincidencia en
   `internal/version/version.go`, `build/config.yml`, `frontend/package.json`,
   `frontend/package-lock.json`, `build/windows/info.json`,
   `build/windows/wails.exe.manifest`, MSIX/NSIS y `README.md`/`SPEC.md`/`AGENTS.md` si mencionan versión.
3. `go vet ./...`, `go test ./...`, `govulncheck`.
4. `wails3 generate bindings` + `git diff --exit-code frontend/bindings`.
5. `wails3 task build` con `GO2DRIVE_CLIENT_ID`/`GO2DRIVE_CLIENT_SECRET` (verificar el mensaje de credenciales embebidas).
6. Smoke tests: `bin\go2drive.exe --version` y `--self-test`.
7. Generar `release/vX.Y.Z/`: exe, `SHA256SUMS.txt`, `RELEASE_NOTES.md`, `stable.json` borrador.
8. Test E2E local del updater: servir el manifest con un servidor local, compilar 0.1.0 y 0.2.0 (para esto conviene cambiar `version.Version` de `const` a `var` e inyectar con `-ldflags -X` en builds de prueba) y probar check → descarga → swap → relanzamiento, firma inválida, digest corrupto y directorio no escribible.
9. Imprimir checklist. **No publicar.**

### 8.2 Desarrollador — `task release:publish VERSION=0.2.0`

1. Checklist manual: instalar la versión anterior, interceptar un `.docx`, actualizar, verificar la integración HKCU y el rollback ante un artefacto corrupto.
2. Firmar `stable.json` con la clave Ed25519 → `stable.json.sig`.
3. Publicar un release **draft**: subir `.exe` → `SHA256SUMS.txt` → `stable.json` → `stable.json.sig`; recién ahí publicar. Así nadie ve un manifest apuntando a un asset inexistente.
4. Tag `vX.Y.Z` en `main`; opcionalmente espejar el binario a la rama `releases` de GitLab para descarga humana.

Cuando exista un runner Windows (GitHub Actions o GitLab self-hosted), mover los pasos 1–7 a CI con un job manual de publicación.

---

## 9. Archivos a crear / modificar

| Archivo | Cambio |
| --- | --- |
| `main.go` | `updater.HandleHelperMode()` al inicio; `app.Updater.Init(...)`; chequeo inicial. |
| `go.mod` | Sin dependencias nuevas (el updater ya está en Wails v3.1.0). |
| `internal/update/feed.go` (nuevo) | Provider + verificación del manifest firmado. |
| `internal/update/pubkey.go` (nuevo) | Clave pública Ed25519. |
| `internal/update/state.go` (nuevo) | Estado persistente (`update-state.json`, escritura atómica). |
| `internal/update/writable_windows.go` (nuevo) | Detección de directorio escribible. |
| `internal/update/*_test.go` (nuevo) | Tests del feed y la verificación. |
| `internal/config/config.go` | `AutoCheckUpdates`, `UpdateChannel`. |
| `internal/ui/service.go` | Métodos de update, eventos y chequeo de cola ocupada. |
| `internal/tray/tray.go` | Ítem “Actualizar a vX.Y.Z…”. |
| `internal/cli/cli.go` | `--version`, `--self-test`. |
| `internal/processor/processor.go` | `Busy()` (opcional, para no cortar subidas). |
| `frontend/index.html` | Tarjeta “Actualizaciones” en la pestaña Sistema. |
| `frontend/src/main.ts` | Bindings, estados, progreso y acciones. |
| `Taskfile.yml` | `version:check`, `release:prepare`, `release:publish`. |
| `RELEASING.md` | Pipeline de feed firmado y orden de publicación. |
| `SPEC.md` | Módulo de actualizaciones y fin de la limitación “canal de actualización”. |

---

## 10. Fases

| Fase | Contenido |
| --- | --- |
| **0.2.0 — base** | `--version`, `--self-test`, `internal/update/feed`, `app.Updater` + `WindowNone`, `HandleHelperMode` temprano, tarjeta Actualizaciones (check/descargar/reiniciar), scripts `release:prepare`/`release:publish`, feed en GitHub Releases. |
| **0.3.0 — comodidad** | Chequeo automático, tray + toast, skip persistente, detección de directorio no escribible con fallback manual y aviso de cola ocupada. |
| **0.4.0+ — robustez** | Authenticode, CI con runner Windows, canal `beta`, arm64 y deltas solo si el binario crece. |

---

## 11. Decisiones abiertas (confirmar antes de implementar)

1. **Hosting del feed**: GitHub Releases público (rápido, gratis) vs Cloudflare R2 con dominio propio (más control).
2. **UX de instalación**: solo aviso + botón “Reiniciar y actualizar” (recomendado) vs “instalar al salir” / automático.
3. **Firma**: manifest completo firmado con provider propio (recomendado) vs `providers/endpoint` con firma solo del digest (acepta riesgo de downgrade).
4. **Pipeline**: script local firmado por el desarrollador (encaja con el flujo actual) vs CI con runner Windows desde el inicio.

---

## 12. Evidencia técnica consultada

- Módulo local: `%GOMODCACHE%\github.com\wailsapp\wails\v3@v3.1.0\pkg\updater\`
  - `updater.go`: `Init`, `Check`, `DownloadAndInstall`, `CheckAndInstall`, `Restart`, `State`.
  - `helper.go` / `helper_windows.go`: protocolo `WAILS_UPDATER_HELPER*`, rename-aside, rollback y barrido de `.old.*`.
  - `download.go`: staging `wails-update-*` al lado del target y hash en streaming.
  - `verify.go`: Ed25519 firma el **digest**; `Config.PublicKey` hace la firma obligatoria.
  - `providers/endpoint/endpoint.go`: manifest `schemaVersion` 1, URL relativa, digest/signature en base64.
  - `providers/github/github.go`: solo digest vía sidecar de checksums, sin firma.
  - `pkg/application/application.go`: `New()` llama a `updater.HandleHelperMode()`.
- Repositorio GitLab privado: `curl` a `/-/raw/releases/...` devuelve 302 a login.
- `internal/ui/service.go`: toda la integración Windows usa `os.Executable()`.
- `internal/processor/processor.go`: `Close()` cancela el contexto y espera a los workers.

---

## 13. Checklist para retomar la implementación

- [ ] Confirmar las 4 decisiones de la §11.
- [ ] Crear `internal/update/feed` + tests (manifest firmado, URL relativa, semver, errores).
- [ ] Agregar `updater.HandleHelperMode()` al inicio de `main.go` (antes del mutex).
- [ ] Inicializar `app.Updater` con `WindowNone` y el provider propio.
- [ ] Agregar `--version` y `--self-test` al fast-path CLI.
- [ ] Persistir `update-state.json` y la detección de directorio escribible.
- [ ] Exponer los métodos/eventos en `internal/ui` y la tarjeta en el frontend.
- [ ] Agregar las tareas `version:check`, `release:prepare` y `release:publish`.
- [ ] Publicar el primer release `0.2.0` y probar el ciclo completo desde `0.1.0` (actualización manual inicial).
