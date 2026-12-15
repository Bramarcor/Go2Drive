# UPDATES.md — Sistema de actualizaciones de Go2Drive

> **Estado:** núcleo del updater (Hito 2), integración Wails/UI/tray/E2E local (Hito 3), pipeline CI/artefactos firmados + releases `v0.2.0`/`v0.2.1` publicados y validados (Hito 4), sitio GitHub Pages + Code signing policy + política de privacidad publicados y formulario enviado a SignPath Foundation (2026-12-15) + integración de firma preparada en el workflow (apagada) (Hito 5) implementados; firma Authenticode pendiente de aprobación/respuesta de SignPath Foundation. Este documento es la fuente de verdad para las próximas sesiones de trabajo; al retomar, leer §13 → Hito 5 → «PENDIENTE al aprobar SignPath» y `.signpath/README.md`.
> **Rama:** `main` · **Base:** `0.2.1` · **Actualizado:** 2026-12-15
> **Alcance:** cómo una instalación existente detecta, descarga, verifica e instala un release nuevo sin reinstalar, sin UAC y sin tocar el registro.
> **Estrategia acordada:** migrar el repositorio a **GitHub público**, usar **GitHub Releases** como canal de distribución/feed del updater y postular a **SignPath Foundation** (gratuito para proyectos Open Source) para firmar cada `.exe` automáticamente desde **GitHub Actions** (`windows-latest`).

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

### Contexto histórico y decisión de hosting

Originalmente el repositorio vivía privado en GitLab (`origin https://gitlab.com/bramarcor/go2drive.git`), donde `curl -I .../-/raw/releases/v0.1.0/SHA256SUMS.txt` redirige a `/users/sign_in`, impidiendo descargas anónimas y obligando a mantener binarios de ~26 MB en una rama huérfana de Git.

**Decisión tomada:** migrar el proyecto a un **repositorio público en GitHub** y usar sus servicios integrados:

1. **GitHub Releases público en el mismo repo (elegido):**
   - Los binarios compilados se adjuntan como *Release Assets* sin entrar en el historial de Git.
   - Assets por release: `go2drive-windows-amd64.exe` (firmado con Authenticode una vez aprobado SignPath), `SHA256SUMS.txt`, `stable.json` y `stable.json.sig` (subidos en estado *Draft* y publicados recién al final; los *Pre-releases* quedan excluidos de `latest`).
   - URL estable del feed (sin API y sin rate limit):
     `https://github.com/<owner>/go2drive/releases/latest/download/stable.json`
   - El manifest puede usar una URL relativa al asset hermano.
   - Además, hacer público el repo en GitHub habilita **GitHub Actions** (`windows-latest`) y el programa gratuito **SignPath Foundation** para firma de código Open Source.
2. **Cloudflare R2 / S3 + dominio propio** (alternativa futura si hiciera falta):
   - `https://dl.go2drive.app/stable.json`, `stable.json.sig`, `go2drive-0.2.0.exe`.
   - Costo casi cero, control total del orden de publicación, sin límites de API.
3. **GitLab privado / Package Registry**: descartado; requiere token y no se puede embeber un PAT en el binario.

La confianza no depende del hosting: depende de la firma del manifest (Ed25519) y de la firma del ejecutable (Authenticode).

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
      "url": "https://github.com/Bramarcor/Go2Drive/releases/download/v0.2.0/go2drive-windows-amd64.exe",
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

- `url` puede ser relativa en el protocolo, pero el pipeline de Hito 4 genera **URL absoluta al tag** para evitar que los redirects de GitHub Releases hacia el CDN rompan la resolución relativa. `internal/update/feed.go` autentica la URL completa mediante la firma Ed25519 del manifest.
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

- **Clave privada:** **fuera del repo**, en el gestor de secretos del desarrollador o variable protegida de CI.
- **Clave pública:** commiteada en `internal/update/pubkey.go`.
- **Formato acordado:** `UPDATER_ED25519_KEY` y la constante `publicKeyBase64` de `internal/update/pubkey.go` son base64 estándar de la semilla privada (32 bytes) y de la clave pública (32 bytes), respectivamente. `stable.json.sig` contiene en base64 la firma Ed25519 (64 bytes) sobre los bytes exactos de `stable.json`.
- **Alternativa rápida (menos segura):** `providers/endpoint` + `Config.PublicKey` firmando solo el digest. *(Descartada: se implementó el provider propio con manifest completo firmado.)*

### 5.4 Firma Authenticode del binario (Windows / Smart App Control)

La firma Ed25519 anterior solo valida que el `.exe` descargado por el updater proviene del canal oficial, pero **no satisface a Windows** al ejecutar el binario. En Windows 10/11 intervienen dos controles distintos:

| Control | Qué verifica | Impacto en Go2Drive (portable o auto-actualizado) |
| --- | --- | --- |
| **SmartScreen** | Reputación y Mark-of-the-Web (MoTW) | En descargas manuales sin firma muestra advertencia (*"Más información → Ejecutar de todas formas"*). |
| **Smart App Control** *(Windows 11)* | Reputación en la nube de Microsoft **o** firma **Authenticode** de una CA confiable | **Bloquea la ejecución sin botón para omitir**, incluso en modo portable (carpeta local) o tras un auto-update sin MoTW, si el binario no tiene reputación previa ni firma válida. |

Reglas para el diseño del updater y releases:

1. **Cada release/update debe firmarse de nuevo:** la firma Authenticode sella el hash del `.exe` concreto dentro del binario. Al compilar una versión nueva (`0.2.0` → `0.2.1`), el ejecutable cambia y **debe volver a firmarse** como paso final del build (se reutiliza el mismo certificado vigente; no se compra uno por versión).
2. **Orden obligatorio en el pipeline:** firmar con Authenticode **modifica** el `.exe` y cambia su SHA-256. El orden siempre debe ser:
   1. Compilar `go2drive.exe`.
   2. Firmar `go2drive.exe` con Authenticode (y *timestamping* RFC 3161 para que la firma siga siendo válida cuando venza el certificado).
   3. Calcular `SHA256SUMS.txt` y el `digest` del `stable.json` sobre el `.exe` **ya firmado**.
   4. Firmar `stable.json` con Ed25519 (`stable.json.sig`).
3. **Firma dual en un mismo release:** Ed25519 protege la integridad/origen del *feed* antes del swap; Authenticode protege la ejecución del nuevo `.exe` frente a Windows después del swap.

#### Sitio público y políticas (requisitos de signpath.org/apply)

SignPath Foundation exige portada, página de descarga, **Code signing policy** y política de privacidad accesibles públicamente:

- Sitio estático en `docs/` publicado con GitHub Pages (`main` → `/docs`): `https://bramarcor.github.io/Go2Drive/` con `index.html`, `download.html`, `code-signing.html` y `privacy.html` (assets en `docs/assets/`).
- `CODE_SIGNING.md` y `PRIVACY.md` en la raíz del repo, enlazados desde `README.md` y desde el sitio.
- La Code signing policy incluye la frase exacta *"Free code signing provided by SignPath.io, certificate by SignPath Foundation"*, los roles Authors/Reviewers/Approvers (`Bramarcor`, mantenedor único) y el alcance de lo que se firma.
- Cada `release-notes/vX.Y.Z.md` debe incluir la línea **Code signing policy** con la frase y el link al sitio (validado por `release:prepare`).
- El estado actual ("pendiente de aprobación") se actualiza en `README.md`, `docs/*.html`, `CODE_SIGNING.md` cuando SignPath apruebe la suscripción.

#### Integración preparada en CI (apagada hasta aprobación)

- `.signpath/artifact-configuration.xml`: `<pe-file path="go2drive.exe" product-name="Go2Drive" product-version="${version}" company-name="Bramarcor">` + `<authenticode-sign />`; parámetro `version` obligatorio.
- `.github/workflows/release.yml`:
  - Permiso `actions: read`.
  - Paso **Detect SignPath configuration**: si existen `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`, define `SIGNPATH_ENABLED=true`; si no existe ninguno, `false` (publica sin firmar como antes); si existe solo uno, falla.
  - Si está activo: `actions/upload-artifact@v7` (`archive: false`, name `go2drive-unsigned`) → `signpath/github-action-submit-signing-request@v3` (`project-slug` default `go2drive`, `signing-policy-slug` default `release-signing`, `artifact-configuration-slug` default `go2drive-release`, sobreescribibles con variables `SIGNPATH_*_SLUG`, `wait-for-completion: true`, timeout 3600 s, `output-artifact-directory: dist/signed`, `skip-decompress: true`, `parameters: version: "${{ env.RELEASE_VERSION }}"`) → **Verify Authenticode signature** en PowerShell (`Status=Valid`, firmante contiene `SignPath Foundation`, `TimeStamperCertificate` presente, `--version` sobre el `.exe` firmado).
  - El paso **Generate signed update manifest** usa `dist/signed/go2drive.exe` si se firmó o `bin/go2drive.exe` si no, lo copia a `dist/release/go2drive-windows-amd64.exe` y recién entonces hashea/manifiesta.
- Checklist de activación y slugs en `.signpath/README.md`; `RELEASING.md` §4 y §6 actualizados.

#### Opciones de certificado para distribución pública

| Opción | Costo aproximado | Requisitos y notas |
| --- | --- | --- |
| **SignPath Foundation** | Gratis | Solo proyectos Open Source públicos con licencia aprobada por OSI, sin código propietario y compilados desde CI/CD (GitHub Actions, GitLab CI, etc.). El publicador figura como *SignPath Foundation*. *(Requiere hacer público el repo si hoy es privado).* |
| **Certum Open Source Code Signing** | ~€25–€49 / año | Para desarrolladores individuales de proyectos Open Source (firma en la nube *SimplySign*). Forma parte del programa raíz de Microsoft, aunque un binario recién compilado puede tardar en ganar reputación en SmartScreen hasta acumular descargas. |
| **Azure Artifact Signing** *(antes Trusted Signing)* | \$9.99 USD / mes (~5.000 firmas/mes) | Firma en la nube sin token físico. La validación para **desarrolladores individuales** está restringida a **EE. UU. y Canadá**; fuera de esos países exige una organización/empresa registrada en un país habilitado. |
| **CA comercial (DigiCert, Sectigo, SSL.com, GlobalSign)** | \$200–\$600+ USD / año | Válido para cualquier proyecto (público o privado); requiere token HSM/USB o firma en la nube de la CA. |

*(Nota: publicar como MSIX en Microsoft Store evita pagar certificado externo porque Microsoft firma el paquete, pero está descartado en la §2 porque virtualiza `HKCU`, instala en `WindowsApps` de solo lectura y rompe asociaciones, `SendTo`, menú contextual y el auto-update in-place).*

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
- **Sin Authenticode (Smart App Control / SmartScreen):** aunque el auto-update descarga sin Mark-of-the-Web y evita el aviso de descarga manual de SmartScreen, en equipos con **Smart App Control** activo (Windows 11) cualquier `.exe` nuevo sin reputación ni firma Authenticode puede ser **bloqueado directamente sin opción de omitir** al relanzarse tras el swap. Por eso la firma Authenticode (§5.4) es obligatoria para distribución pública sin bloqueos; mientras no haya firma, documentar en `RELEASE_NOTES.md` que es un binario sin firmar.
- **Multi-usuario**: cada usuario tiene su `%LOCALAPPDATA%`; el exe puede ser compartido. Si está en una ruta de otro usuario sin permiso de escritura, cae en el caso “no escribible”.
- **Bootstrap**: los equipos con `0.1.0` no tienen updater; la primera actualización a `0.2.0` es manual, una sola vez.

---

## 8. Pipeline de release (GitHub Actions + SignPath + validación local)

Con la migración a GitHub público, el pipeline oficial pasa a **GitHub Actions** (`windows-latest`) en `.github/workflows/release.yml` para cumplir el requisito de SignPath Foundation (build reproducible y verificable en CI, nunca desde PC local). Para pruebas locales E2E antes de publicar se mantienen tareas en `Taskfile.yml`.

### 8.1 Prerrequisitos únicos de migración a GitHub + SignPath

Antes de publicar en GitHub o solicitar el alta en **SignPath Foundation**:

1. **Auditoría de historial Git:** verificar que ningún commit previo en `main` (ni otras ramas a migrar) contenga `.env`, `token.json`, `GO2DRIVE_CLIENT_SECRET` ni claves privadas.
2. **Licencia OSI (`LICENSE`):** agregar archivo `LICENSE` en la raíz (ej. MIT o Apache-2.0); obligatorio para calificar como Open Source en SignPath.
3. **Metadatos definitivos del binario:** reemplazar `My Company` / `My Product` en `build/config.yml` y `build/windows/info.json` por los valores reales de **Go2Drive**.
4. **Secretos en GitHub Actions:** configurar `GO2DRIVE_CLIENT_ID`, `GO2DRIVE_CLIENT_SECRET`, la clave privada Ed25519 del feed (`UPDATER_ED25519_KEY`) y, tras la aprobación de SignPath, `SIGNPATH_API_TOKEN` / `SIGNPATH_ORGANIZATION_ID`.
5. **Sitio y políticas para SignPath (Hito 5):** GitHub Pages habilitado en `main` → `/docs`; `README.md`, `CODE_SIGNING.md`, `PRIVACY.md` y las páginas de descarga/release enlazan la Code signing policy.

### 8.2 Validación local / Agente — `wails3 task release:prepare VERSION=0.2.0`

1. Exigir worktree limpio, rama `main`, tag inexistente.
2. `version:check` (`go run ./cmd/release-tool version-check --version 0.2.0`): verificar coincidencia estricta en
   `internal/version/version.go`, `build/config.yml`, `frontend/package.json`,
   `frontend/package-lock.json`, `build/windows/info.json`,
   `build/windows/wails.exe.manifest`, MSIX (`X.Y.Z.0`), NSIS (`build/windows/nsis/wails_tools.nsh`),
   Linux, macOS, iOS y Android (`versionName`; `versionCode` se incrementa manualmente). Las menciones históricas en docs no se exigen.
3. Exigir `release-notes/vX.Y.Z.md` no vacío.
4. Construir el frontend (`npm run build --prefix frontend`) para que exista `frontend/dist` embebible; luego `go vet ./...`, `go test ./...`, `govulncheck` (`go run golang.org/x/vuln/cmd/govulncheck@latest ./...`).
5. `wails3 generate bindings -clean=true -ts -i` + verificar que `frontend/bindings` no cambió.
6. `wails3 task build` con `GO2DRIVE_CLIENT_ID`/`GO2DRIVE_CLIENT_SECRET` (verificar el mensaje de credenciales embebidas).
7. Smoke tests: `bin\go2drive.exe --version` y `--self-test`.
8. Test E2E local del updater (`release:e2e`): swap/relanzamiento real por helper, firma inválida y digest corrupto.
9. Verificar que la validación no dejó cambios versionados e imprimir checklist. **No crea commits/tags ni publica.**

### 8.3 Pipeline CI oficial (`.github/workflows/release.yml`) al crear tag `vX.Y.Z`

1. Ejecutar en `windows-latest`: validar tag/versión con `release-tool version-check --tag`, exigir `release-notes/vX.Y.Z.md`, construir frontend (`npm run build --prefix frontend`) para `go:embed`, correr `go vet ./...`, `go test ./...`, verificación de `frontend/bindings` y E2E del updater.
2. Compilar `go2drive.exe` con `wails3 task build` usando los secretos `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET` (fallar si faltan).
3. Copiar el binario a `dist/release/go2drive-windows-amd64.exe`. *(Hito 5: insertar aquí la firma **Authenticode** + timestamp RFC 3161 con **SignPath Foundation** antes de hashear; en Hito 4 se omite y las notas aclaran que el binario no está firmado.)*
4. Con `cmd/release-tool manifest` y `UPDATER_ED25519_KEY`, sobre el `.exe` definitivo, generar `SHA256SUMS.txt`, `stable.json` (URL absoluta al tag, `publishedAt` = hora UTC del workflow) y `stable.json.sig`. La herramienta valida que la clave privada derive a la pública de `internal/update/pubkey.go`.
5. Crear el Release en **GitHub Releases** en estado **Draft** (o reutilizar un Draft existente; falla si ya está publicado), subir `.exe` → `SHA256SUMS.txt` → `stable.json` → `stable.json.sig`.
6. El mantenedor verifica el Draft y lo publica manualmente; recién entonces `releases/latest/download/stable.json` queda público. El workflow no publica.

*(La antigua rama huérfana `releases` de GitLab, archivo histórico de `v0.1.0`, fue eliminada al completar la migración a GitHub Releases).*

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
| `Taskfile.yml` | `version:check`, `release:prepare` (validación y test E2E local). |
| `LICENSE` (nuevo) | Licencia OSI (MIT / Apache-2.0) requerida para repo público y SignPath Foundation. |
| `build/config.yml` y `build/windows/info.json` | Metadatos definitivos de Go2Drive (reemplazar `My Company` / `My Product`). |
| `.github/workflows/release.yml` (nuevo) | Build en `windows-latest`, firma Authenticode (SignPath), firma Ed25519 y subida a GitHub Releases. |
| `cmd/release-tool/` + `internal/release/` (nuevo) | `version-check`, generación/firma de `stable.json`/`.sig`/`SHA256SUMS.txt` y orquestación de `release:prepare`. |
| `release-notes/v0.2.0.md` (nuevo) | Notas por versión usadas como body del Release y `notes` del manifest. |
| `RELEASING.md` | Publicación de releases en GitHub Releases + SignPath. |
| `SPEC.md` | Módulo de actualizaciones y fin de la limitación “canal de actualización”. |
| `docs/` (nuevo) | Sitio GitHub Pages: `index.html`, `download.html`, `code-signing.html`, `privacy.html`, `assets/style.css`, `assets/appicon.svg`, `.nojekyll`. |
| `CODE_SIGNING.md`, `PRIVACY.md` (nuevo) | Políticas públicas canónicas en Markdown (requisito de SignPath Foundation). |
| `.signpath/artifact-configuration.xml`, `.signpath/README.md` (nuevo) | Artifact Configuration con restricciones de metadatos y checklist de activación de SignPath. |

---

## 10. Hitos validables y testeables

El roadmap se divide en **5 hitos incrementales**, cada uno con alcance acotado y verificación objetiva antes de pasar al siguiente:

| Hito | Alcance | Cómo se valida / testea |
| --- | --- | --- |
| **Hito 1 — Migración a GitHub y preparación OSS** | Auditoría de historial Git sin secretos, archivo `LICENSE` (OSI), metadatos definitivos en `build/config.yml` y `build/windows/info.json`, repo público en GitHub y secretos OAuth en GitHub Actions. | Revisión de `git log` sin `.env`/`token.json`; `go vet ./...`, `go test ./...`, `wails3 task build` y verificación de *Propiedades → Detalles* en `bin\go2drive.exe`. |
| **Hito 2 — Núcleo puro del updater, config y CLI** | `internal/update/` (`pubkey.go`, `feed.go`, `state.go`, `writable_windows.go`), `auto_check_updates`/`update_channel` en `internal/config/config.go` y flags `--version`/`--self-test` en `internal/cli/cli.go`. | `go test ./internal/update/... ./internal/config/... ./internal/cli/...` con `httptest.Server` (manifest válido, firma rota, downgrade, URL relativa, directorio no escribible, migración de `config.json`); ejecutar `bin\go2drive.exe --version` y `--self-test` (exit `0` sin levantar Wails/daemon). |
| **Hito 3 — Integración Wails, UI, tray y E2E local** | `updater.HandleHelperMode()` al inicio de `main.go`, `app.Updater.Init(...)` con `WindowNone`, `Queue.Busy()`, servicio/eventos en `internal/ui`, ítem en `internal/tray`, toast único en `internal/notify` y tarjeta **Actualizaciones** en `frontend/`. | `wails3 generate bindings`, `npm run build` (`frontend/`), `go vet ./...`, `go test ./...`, `wails3 task build` + **test E2E con servidor HTTP local**: check → descarga → `StateReady` → reinicio → swap por helper → relanzamiento, firma inválida, digest corrupto con rollback, cola ocupada y carpeta solo lectura. |
| **Hito 4 — Pipeline CI en GitHub Actions y `v0.2.0`** | Tareas `version:check` y `release:prepare` en `Taskfile.yml`; workflow `.github/workflows/release.yml` en `windows-latest` que compila, genera `SHA256SUMS.txt`, crea y firma `stable.json` (`stable.json.sig`) y sube Draft Release en GitHub. | Ejecutar workflow con `v0.2.0` (instalación manual única desde `0.1.0`) y un release de prueba `0.2.1`; verificar descarga anónima (`200 OK` en `releases/latest/download/stable.json`), SHA-256 coincidente y auto-actualización real `0.2.0 → 0.2.1`. |
| **Hito 5 — Firma gratuita OSS con SignPath Foundation** | Sitio GitHub Pages con home/descarga, Code signing policy y privacidad; postulación del repo público en SignPath; alta de `SIGNPATH_API_TOKEN` / `SIGNPATH_ORGANIZATION_ID` y paso `signpath/github-action-submit-signing-request` en `.github/workflows/release.yml` **antes** de calcular hashes/manifest. *(Luego: canal `beta`, `arm64`, deltas si aplica).* | Verificar firma Authenticode + timestamp (`Get-AuthenticodeSignature .\go2drive.exe` → `Valid`) y probar descarga manual + auto-update en Windows 11 con **Smart App Control** activado sin bloqueos. |

---

## 11. Decisiones (resueltas y abiertas)

1. **Hosting del feed (RESUELTO):** **GitHub Releases público** en el mismo repositorio migrado a GitHub (`https://github.com/<owner>/go2drive/releases/latest/download/stable.json`).
2. **Pipeline y firma del binario (RESUELTO):** **GitHub Actions (`windows-latest`) + SignPath Foundation** (gratuito para proyectos Open Source).
3. **UX de instalación (RESUELTO):** solo aviso en UI/tray + botón “Reiniciar y actualizar”; el usuario decide cuándo reiniciar.
4. **Firma del feed (RESUELTO):** manifest completo firmado (`stable.json` + `stable.json.sig`) con provider propio (`internal/update/feed.go`); `stable.json.sig` se verifica sobre los bytes exactos del manifest antes de parsearlo.

### Decisiones de implementación del Hito 3 (RESUELTAS)

5. **Contrato UI (RESUELTO):** snapshot propio `update.UpdateState` devuelto por `GetUpdateState()` y emitido en `update:state`; el progreso se emite en `update:progress`. Métodos bloqueantes (`CheckForUpdates`, `DownloadUpdate`, `InstallUpdate(force)`, `SkipVersion`, `OpenManualDownload`, `ConsumeUpdateFocus`).
6. **Orquestación (RESUELTO):** `internal/update.Manager` envuelve al updater de Wails, persiste `update-state.json`, administra el ticker propio, skip/notify y hooks; `internal/ui/service.go` delega y `main.go` conecta tray/notificar/eventos.
7. **Cola ocupada (RESUELTO):** `Queue.Busy()` cuenta workers activos y trabajos en cola (no archivos retenidos esperando login). `InstallUpdate(false)` devuelve `update.ErrQueueBusy`; la UI pide confirmación y reintenta con `force=true`.
8. **Skip y notificaciones (RESUELTO):** “Más tarde” persiste `SkippedVersion` y llama a `app.Updater.SkipVersion`; “Buscar actualizaciones” manual limpia el skip. `NotifiedVersion` se persiste para mostrar el toast una sola vez por versión y solo en chequeos automáticos.
9. **Chequeo automático y canal (RESUELTO):** `app.Updater.Init` usa `CheckInterval: 0`; `Manager.SetAutoCheck` corre un ticker propio (20 s inicial, 6 h) que solo ejecuta `Check` y avisa (no descarga). `auto_check_updates=false` apaga solo lo automático; el botón manual sigue disponible. El canal queda fijo en `stable`.
10. **Tray y toast (RESUELTO):** el ítem dinámico del tray y el clic en el toast abren la configuración en la tarjeta **Actualizaciones** (vía `FocusUpdates`/`ConsumeUpdateFocus` y evento `update:open`); nunca reinician directamente.
11. **Carpeta no escribible (RESUELTO):** `canSelfUpdate=false` oculta los botones de auto-update y muestra “Descargar manualmente”, que abre `https://github.com/Bramarcor/Go2Drive/releases/latest`.
12. **E2E local (RESUELTO):** `version.Version`, `DefaultFeedURL` y `publicKeyBase64` son variables sobreescribibles con `-ldflags -X` solo para builds de prueba; `task release:e2e` compila dos versiones contra un `httptest` local y valida swap/relanzamiento real por helper, firma inválida y digest corrupto. En terminales con Job de Windows sin `CREATE_BREAKAWAY_FROM_JOB`, el test invoca el modo helper directamente tras la descarga verificada (el swap y relanzamiento siguen siendo los reales).

### Decisiones de implementación del Hito 4 (RESUELTAS)

13. **Nombre del asset (RESUELTO):** `go2drive-windows-amd64.exe`; `stable.json` conserva `filename: go2drive.exe` como nombre interno que usa el updater.
14. **URL del artefacto (RESUELTO):** URL absoluta al tag (`https://github.com/Bramarcor/Go2Drive/releases/download/vX.Y.Z/go2drive-windows-amd64.exe`) para no depender de la resolución relativa tras los redirects de GitHub Releases.
15. **Generador del manifest (RESUELTO):** helper Go versionado `cmd/release-tool` + lógica testeable en `internal/release`; lee `UPDATER_ED25519_KEY` (base64 de semilla de 32 bytes), valida contra `internal/update.PublicKey` y firma los bytes exactos de `stable.json`.
16. **Notas de release (RESUELTO):** archivo por versión `release-notes/vX.Y.Z.md`; alimenta el body del Release y `notes` del manifest.
17. **Publicación del Release (RESUELTO):** el workflow crea/reutiliza un Draft y sube todos los assets en orden; el mantenedor publica manualmente tras verificar. Si el Release ya está publicado, el workflow falla.
18. **Workflow (RESUELTO):** solo `push` de tags `v*.*.*`; valida tag/versión, exige secretos OAuth y Ed25519, instala dependencias de `build/icon-work`, verifica bindings y ejecuta el E2E del updater también en CI.
19. **`version:check` (RESUELTO):** estricto para metadatos de build (incluidos NSIS y MSIX `X.Y.Z.0`) y laxo para menciones históricas de docs y el placeholder de `frontend/index.html`; `versionCode` de Android se incrementa manualmente.
20. **`release:prepare` (RESUELTO):** solo valida e imprime checklist; no crea commits, tags ni pushea. Usa `go run golang.org/x/vuln/cmd/govulncheck@latest ./...`, exige worktree limpio en `main`, tag inexistente, credenciales OAuth y notas de release.
21. **`v0.2.1` (RESUELTO):** queda publicada como `latest` (el canal es fijo `stable`); no se borra ni reutiliza.
22. **`publishedAt` (RESUELTO):** hora UTC del momento de generación del manifest en el workflow.

### Decisiones de implementación del Hito 5 (parciales)

23. **Sitio público (RESUELTO):** estático en `docs/`, publicado con GitHub Pages (`main` → `/docs`) en `https://bramarcor.github.io/Go2Drive/`; sin build ni framework (HTML/CSS vanilla, español con los términos y frases exigidos por SignPath en inglés).
24. **Políticas (RESUELTO):** `CODE_SIGNING.md` y `PRIVACY.md` en la raíz; el sitio las refleja y `README.md` las enlaza. Contacto vía GitHub Issues, sin publicar email. Estado de firma indicado como pendiente de aprobación hasta que SignPath esté activo.
25. **Notas de release (RESUELTO):** cada `release-notes/vX.Y.Z.md` nueva incluye al pie la línea **Code signing policy** con la frase requerida y link al sitio; `release:prepare` falla si falta.
26. **Integración CI de SignPath (RESUELTO):** preparada y apagada por defecto; se activa solo cuando existen `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`, falla si hay solo uno y deja el release sin firmar si no hay ninguno. Timeout de espera de aprobación 3600 s. Slugs por defecto `go2drive` / `release-signing` / `go2drive-release`, sobreescribibles con variables `SIGNPATH_PROJECT_SLUG`, `SIGNPATH_SIGNING_POLICY_SLUG`, `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG`. La verificación posterior a la firma exige `Status=Valid`, firmante `SignPath Foundation`, timestamp RFC 3161 y `--version` correcto antes de hashear/manifestar.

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

## 13. Checklist por hitos para retomar en próximas sesiones

### Hito 1 — Migración a GitHub y preparación Open Source
- [x] Auditar historial Git para confirmar que no existan `.env`, `token.json` ni secretos en commits pasados.
- [x] Agregar archivo `LICENSE` en la raíz (MIT, © 2026 Bramarcor).
- [x] Reemplazar metadatos de plantilla (`My Company` / `My Product`) en `build/config.yml`, `build/windows/info.json` y assets de todas las plataformas (`Bramarcor` / `Go2Drive` / `com.bramarcor.go2drive`).
- [x] Crear el repositorio público en GitHub (`https://github.com/Bramarcor/Go2Drive`) y subir `main`.
- [x] Configurar secretos (`GO2DRIVE_CLIENT_ID`, `GO2DRIVE_CLIENT_SECRET`) en GitHub Actions.
- [x] **Validación:** `go vet ./...`, `go test ./...`, `wails3 task build` y verificar metadatos reales en el `.exe`.

### Hito 2 — Núcleo del updater, config y fast-path CLI
- [x] Confirmar las 2 decisiones pendientes de la §11 (UX de instalación y provider con manifest completo).
- [x] Generar par de claves Ed25519 (pública en `internal/update/pubkey.go`; privada fuera del repo, lista para cargar en el secret `UPDATER_ED25519_KEY`).
- [x] Cargar `UPDATER_ED25519_KEY` (base64 de la semilla de 32 bytes) en GitHub Actions Secrets.
- [x] Crear `internal/update/` (`feed.go`, `semver.go`, `pubkey.go`, `state.go`, `writable_windows.go`, `writable_other.go`) + tests unitarios.
- [x] Agregar `auto_check_updates` y `update_channel` en `internal/config/config.go` (+ tests de migración desde `config.json` viejo).
- [x] Agregar `--version` y `--self-test` en `internal/cli/cli.go` (+ tests).
- [x] **Validación:** `go test ./internal/update/... ./internal/config/... ./internal/cli/...`, `go vet ./...`, `go test ./...` y probar `bin\go2drive.exe --version` / `--self-test`.

### Hito 3 — Integración Wails, UI, tray y E2E local
- [x] Agregar `updater.HandleHelperMode()` al inicio de `main.go` (antes del mutex) e inicializar `app.Updater` con `WindowNone`.
- [x] Exponer `Busy()` en `internal/processor/processor.go`.
- [x] Exponer métodos y eventos en `internal/ui/service.go`, tarjeta **Actualizaciones** en `frontend/` (`index.html`, `src/main.ts`), ítem dinámico en `internal/tray/tray.go` y toast único por versión en `internal/notify`.
- [x] **Validación:** `wails3 generate bindings -clean=true -ts -i`, `npm run build`, `go vet ./...`, `go test ./...`, `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/go2drive.exe .` y `wails3 task release:e2e` (happy path con swap/relanzamiento por helper, firma inválida y digest corrupto; cola ocupada y carpeta no escribible cubiertos por tests unitarios de `Manager`/`DirWritable`).

### Hito 4 — Pipeline CI en GitHub Actions y lanzamiento `v0.2.0`
- [x] Agregar tareas `version:check` y `release:prepare` en `Taskfile.yml` (con `cmd/release-tool` e `internal/release`).
- [x] Crear `.github/workflows/release.yml` en `windows-latest` (build, `SHA256SUMS.txt`, `stable.json`, `stable.json.sig` y Draft Release en GitHub).
- [x] Preparar `release-notes/v0.2.0.md` y bump de versión a `0.2.0` en todos los metadatos.
- [x] **Validación:** publicar `v0.2.0` (actualización manual única desde `0.1.0`) y verificar un ciclo real `0.2.0 → 0.2.1` desde GitHub Releases (`releases/latest/download/stable.json`).
  - `v0.2.0`: `go2drive-windows-amd64.exe` SHA-256 `40ab5b34fdd50f79b605c5fcf5571928f9bbbae81939745900fee32bf220d124`; instalado manualmente en la ruta del binario `0.1.0`.
  - `v0.2.1`: `go2drive-windows-amd64.exe` SHA-256 `88cc39fdbeeb2d34c7f24908a08c4127694383b086d9053234abe58d44d1a696`.
  - Descarga anónima verificada (`200 OK`) de `releases/latest/download/stable.json`, `stable.json.sig`, `SHA256SUMS.txt` y el `.exe`; firma Ed25519 y digest SHA-256 validados contra `internal/update/pubkey.go` y el binario descargado.
  - Auto-actualización real verificada: el binario `0.2.0` detectó `v0.2.1` desde GitHub Releases, la UI descargó/verificó el manifest y el binario, y **Reiniciar y actualizar** ejecutó el helper, reemplazó `go2drive.exe` por `0.2.1` (SHA-256 coincidente) y relanzó el daemon (`app.log`: `version=0.2.1`).

### Hito 5 — Firma gratuita OSS con SignPath Foundation
- [x] Crear sitio estático en `docs/` y habilitar GitHub Pages (`main` → `/docs`): home, descarga, Code signing policy y privacidad en `https://bramarcor.github.io/Go2Drive/`.
- [x] Agregar `CODE_SIGNING.md` y `PRIVACY.md`, enlazarlos en `README.md` y exigir la línea *Code signing policy* en cada `release-notes/vX.Y.Z.md` (validado por `release:prepare`).
- [x] Postular el repositorio público de GitHub en [signpath.org/apply](https://signpath.org/apply) con las URLs del sitio (home, descarga, code signing policy, privacidad) y descripción del proyecto. **Formulario enviado el 2026-12-15; esperando respuesta de SignPath por email.**
- [x] Completar la ficha del repo en GitHub About: descripción, website (`https://bramarcor.github.io/Go2Drive/`) y topics (`desktop-app`, `go`, `google-docs`, `google-drive`, `oauth2`, `office`, `wails`, `windows`).
- [x] Preparar `.signpath/artifact-configuration.xml` y los pasos condicionales de firma/verificación en `.github/workflows/release.yml` (apagados sin secretos).

#### PENDIENTE al aprobar SignPath (retomar desde acá en una sesión nueva)

1. Leer `.signpath/README.md` (checklist completo) y `RELEASING.md` §6.
2. Instalar la [SignPath GitHub App](https://github.com/apps/signpath) en el repo y vincular el conector `GitHub.com` al proyecto si SignPath lo indica.
3. En SignPath: crear/verificar proyecto con slug `go2drive`, cargar `.signpath/artifact-configuration.xml` con slug `go2drive-release`, signing policy `release-signing` con aprobación manual (y `Allow self-approval` para el approver `Bramarcor` si corresponde), crear usuario CI *Submitter* con API token y anotar el Organization ID (GUID). Si algún slug difiere, definir las variables `SIGNPATH_PROJECT_SLUG`, `SIGNPATH_SIGNING_POLICY_SLUG` o `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG` en GitHub.
4. Cargar en GitHub Actions Secrets: `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`.
5. Hacer una release nueva con bump de versión + `release-notes/vX.Y.Z.md` (con la línea *Code signing policy*) → `wails3 task release:prepare VERSION=X.Y.Z` → tag `vX.Y.Z` → push.
6. Aprobar la solicitud de firma en SignPath (link en el run/email) dentro de la hora (timeout del job: 3600 s).
7. Verificar el Draft: `Get-AuthenticodeSignature .\go2drive-windows-amd64.exe` → `Status: Valid`, firmante SignPath Foundation, `TimeStamperCertificate` presente; SHA-256 del binario firmado coincide con `SHA256SUMS.txt` y `stable.json`; `--version` correcto.
8. Publicar el Draft manualmente y probar descarga manual + auto-update en Windows 11 con **Smart App Control** activo.
9. Actualizar el estado de "pendiente de aprobación" a "firmado por SignPath Foundation" en `README.md`, `docs/*.html`, `CODE_SIGNING.md`, `SPEC.md`, `UPDATES.md`, `AGENTS.md`, `.signpath/README.md` y las notas de release.
