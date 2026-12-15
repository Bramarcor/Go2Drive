# RELEASING.md — Proceso de release de Go2Drive

> Documento para mantenedores y agentes. Desde `v0.2.0`, el código vive en `main` del repositorio público de GitHub y cada release se compila y publica como **GitHub Release** mediante **GitHub Actions** (`.github/workflows/release.yml`). La firma **Authenticode** con SignPath Foundation se incorpora en el Hito 5 (ver [`UPDATES.md`](UPDATES.md)).
>
> La antigua rama huérfana `releases` de GitLab (archivo histórico de `v0.1.0`) fue eliminada.
>
> Sitio público (GitHub Pages, `main` → `/docs`): <https://bramarcor.github.io/Go2Drive/> · [Code signing policy](https://bramarcor.github.io/Go2Drive/code-signing.html) · [Privacidad](https://bramarcor.github.io/Go2Drive/privacy.html).

## 1. Modelo de publicación

| Elemento | Uso |
| --- | --- |
| Rama `main` | Código, documentación, tests y notas de release. |
| Tag `vX.Y.Z` | Dispara el workflow `Release` en GitHub Actions. Debe apuntar al commit de `main` con la versión sincronizada. |
| GitHub Release | Estado **Draft** creado por el workflow; el mantenedor lo publica manualmente después de verificar. |
| Asset `go2drive-windows-amd64.exe` | Binario compilado en `windows-latest`. Dentro del manifest actualiza como `filename: go2drive.exe`. |
| Asset `SHA256SUMS.txt` | `<sha256-hex>  go2drive-windows-amd64.exe`. |
| Asset `stable.json` | Manifest firmado que consume el updater (`schemaVersion: 1`, canal `stable`). |
| Asset `stable.json.sig` | Firma Ed25519 (base64 de 64 bytes) sobre los **bytes exactos** de `stable.json`. |

URL pública del feed: `https://github.com/Bramarcor/Go2Drive/releases/latest/download/stable.json`.

Los releases `v0.2.0` y posteriores quedan públicos como `latest`; el canal está fijo en `stable`. No se borran ni reutilizan versiones publicadas.

## 2. Preparar la versión en `main`

### 2.1. Sincronizar la versión

La fuente canónica es `internal/version/version.go`. El bump debe quedar coherente en:

- `internal/version/version.go`
- `build/config.yml`
- `frontend/package.json` y `frontend/package-lock.json` (solo la versión raíz y `packages[""]`)
- `build/windows/info.json`
- `build/windows/wails.exe.manifest`
- `build/windows/msix/app_manifest.xml` y `template.xml` (formato `X.Y.Z.0`)
- `build/windows/nsis/wails_tools.nsh`
- `build/linux/nfpm/nfpm.yaml`
- `build/darwin/Info.plist` y `Info.dev.plist`
- `build/ios/Info.plist` (`X.Y.Z`) y `Info.dev.plist` (`X.Y.Z-dev` en `CFBundleShortVersionString`)
- `build/android/app/build.gradle` (`versionName`; el `versionCode` se incrementa manualmente en cada release)
- `README.md`, `SPEC.md`, `AGENTS.md` y `RELEASING.md` cuando mencionen la versión vigente (las menciones históricas a `v0.1.0` se conservan)

Verificar:

```powershell
wails3 task version:check
wails3 task version:check VERSION=0.2.0
```

Para una versión nueva, además, incrementá manualmente `versionCode` en `build/android/app/build.gradle`.

### 2.2. Crear las notas de release

Creá `release-notes/vX.Y.Z.md` en `main`. Ese archivo se usa como:

- cuerpo del Release de GitHub, y
- campo `notes` de `stable.json` (se muestra en la tarjeta **Actualizaciones**).

Mientras SignPath no esté activo (Hito 4), las notas deben indicar que el binario no lleva firma Authenticode. Para `v0.2.0` también hay que aclarar que la actualización desde `v0.1.0` es manual, una sola vez.

**Code signing policy obligatoria en las notas (requisito de SignPath Foundation):** la página del Release debe mostrar el término *Code signing policy* y la frase exigida. Agregá siempre al final de `release-notes/vX.Y.Z.md`:

```markdown
**Code signing policy:** Free code signing provided by SignPath.io, certificate by SignPath Foundation. Alcance, roles y verificación: https://bramarcor.github.io/Go2Drive/code-signing.html
```

`release:prepare` falla si las notas no contienen el término *Code signing policy*, la frase literal y el enlace a la política.

Cuando SignPath esté activo, las notas deben indicar que el binario está firmado con Authenticode por SignPath Foundation y **no** incluir el aviso de "sin firma".

### 2.3. Commitear el bump y las notas

El worktree debe quedar limpio antes de validar:

```powershell
git switch main
git pull --ff-only
git add .
git commit -m "release: preparar v0.2.0"
```

## 3. Validación local: `release:prepare`

Tener las credenciales OAuth en el entorno o en `.env` (archivo ignorado por Git):

```ini
GO2DRIVE_CLIENT_ID=1234567890-abcdef.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxxxxxxxxxxxxxx
```

Ejecutar desde la raíz de `main`, con el worktree limpio:

```powershell
# En Windows, si wails3 task falla con uname/tail not found:
$env:PATH = "C:\Program Files\Git\usr\bin;$env:PATH"

wails3 task release:prepare VERSION=0.2.0
```

La tarea **no crea commits, tags ni publica**. Verifica en orden:

1. Worktree limpio, rama `main` y tag `vX.Y.Z` inexistente.
2. `version:check` contra `VERSION`.
3. Existencia de `release-notes/vX.Y.Z.md`.
4. Build del frontend (`npm run build --prefix frontend`) para que `frontend/dist` exista antes de `go:embed`.
5. `go vet ./...`, `go test ./...` y `govulncheck` (`go run golang.org/x/vuln/cmd/govulncheck@latest ./...`).
6. `frontend/bindings` sin cambios tras regenerarlo.
7. `wails3 task build` con credenciales OAuth embebidas.
8. Smoke tests: `bin\go2drive.exe --version` y `--self-test`.
9. E2E local del updater (`release:e2e`): swap/relanzamiento real con helper, firma inválida y digest corrupto.
10. Que la validación no haya dejado archivos versionados modificados.

Al final imprime el checklist de publicación.

## 4. Publicar con GitHub Actions

Crear y pushear el tag anotado:

```powershell
git tag -a v0.2.0 -m "Go2Drive v0.2.0"
git push origin v0.2.0
```

El workflow `.github/workflows/release.yml` se ejecuta en `windows-latest` al pushear tags `v*.*.*`:

1. Valida que el tag sea `v` + `internal/version.Version` y que existan las notas.
2. Instala Go 1.27.5, Node, Wails CLI `v3.1.0`, dependencias del frontend y de `build/icon-work`, y construye `frontend/dist` para `go:embed`.
3. Corre `go vet`, `go test`, verificación de bindings y E2E del updater.
4. Compila con `GO2DRIVE_CLIENT_ID` / `GO2DRIVE_CLIENT_SECRET` y verifica el mensaje de credenciales embebidas.
5. Detecta si SignPath está configurado: si existen `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`, sube `bin/go2drive.exe` como artifact (`archive: false`), envía la solicitud de firma (`release-signing`), espera la aprobación manual (timeout 1 h), descarga el binario firmado en `dist/signed/` y verifica `Get-AuthenticodeSignature` (`Valid`, firmante SignPath Foundation, timestamp RFC 3161) y `--version`. Si no existen ambos secretos, sigue sin firmar; si existe solo uno, falla. Detalle en [`.signpath/README.md`](.signpath/README.md).
6. Copia el binario definitivo (firmado si SignPath está activo; si no, `bin/go2drive.exe`) a `dist/release/go2drive-windows-amd64.exe`.
7. Genera `stable.json`, `stable.json.sig` y `SHA256SUMS.txt` con `cmd/release-tool` usando `UPDATER_ED25519_KEY`. El manifest usa URL absoluta al tag y digest SHA-256 del `.exe` definitivo (si se firmó, el SHA-256 es del binario ya firmado).
8. Crea un **Draft Release** (o reutiliza uno existente en borrador; si ya está publicado, falla) y sube los assets en orden: `.exe`, `SHA256SUMS.txt`, `stable.json`, `stable.json.sig`.

El workflow **no publica** el Release. El mantenedor debe:

1. Revisar el workflow y el Draft en GitHub Releases.
2. Descargar `go2drive-windows-amd64.exe`, `SHA256SUMS.txt` y `stable.json`/`.sig`.
3. Confirmar que el SHA-256 coincide y que `stable.json` apunta a la URL/tamaño/digest correctos.
4. Publicar manualmente el Draft. Recién entonces `releases/latest/download/stable.json` queda disponible públicamente.

## 5. Verificar la publicación

```powershell
# Descarga anónima del feed (debe responder 200 después de publicar)
curl.exe -sSI https://github.com/Bramarcor/Go2Drive/releases/latest/download/stable.json

# Hash local del binario descargado
Get-FileHash .\go2drive-windows-amd64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS.txt

# Firma Authenticode (cuando SignPath esté activo: Status Valid + timestamp)
Get-AuthenticodeSignature .\go2drive-windows-amd64.exe |
    Format-List Status, SignerCertificate, TimeStamperCertificate
```

Comprobar también que `https://bramarcor.github.io/Go2Drive/` y sus páginas de descarga, Code signing policy y privacidad respondan por HTTPS.

Validaciones del hito (completadas para `v0.2.0` y `v0.2.1`):

- **`v0.2.0`:** instalar manualmente desde `v0.1.0` una sola vez; verificar que `--version` devuelve `0.2.0` y que la tarjeta **Actualizaciones** consulta el feed.
- **`v0.2.1`:** repetir el bump (metadatos + `release-notes/v0.2.1.md`), `release:prepare`, tag y publicación. Desde `0.2.0`, usar **Buscar actualizaciones → Descargar → Reiniciar y actualizar** y confirmar el swap real a `0.2.1`.
- `v0.2.1` queda publicada como `latest`; no se borra después de la prueba.
- Evidencia registrada en [`UPDATES.md`](UPDATES.md) §13 (hashes, descarga anónima `200 OK`, firma Ed25519 y swap/relanzamiento real `0.2.0 → 0.2.1`).

## 6. Firma Authenticode (Hito 5)

Requisitos ya publicados para la postulación a SignPath Foundation:

- Sitio GitHub Pages en `docs/` (Pages: `main` → `/docs`): home, página de descarga, **Code signing policy** y política de privacidad.
- `CODE_SIGNING.md` y `PRIVACY.md` en la raíz del repo, enlazados desde `README.md` y desde el sitio.
- Las páginas de release deben enlazar la Code signing policy (ver §2.2).

La integración ya está preparada en el repo y permanece **apagada** mientras no existan los secretos de SignPath:

- `.signpath/artifact-configuration.xml`: firma `go2drive.exe` con Authenticode exigiendo `product-name="Go2Drive"`, `product-version="${version}"` y `company-name="Bramarcor"`.
- `.github/workflows/release.yml`: sube `bin/go2drive.exe` con `actions/upload-artifact` (`archive: false`), llama a `signpath/github-action-submit-signing-request@v3` (timeout de aprobación 1 h), verifica `Get-AuthenticodeSignature` (`Valid`, firmante SignPath Foundation, timestamp RFC 3161) y `--version`, y recién entonces copia el binario firmado a `dist/release/` para hashear y manifestar. Sin `SIGNPATH_API_TOKEN`/`SIGNPATH_ORGANIZATION_ID` publica sin firmar; con solo uno de los dos falla.
- Variables opcionales (si los slugs difieren de los defaults): `SIGNPATH_PROJECT_SLUG` (default `go2drive`), `SIGNPATH_SIGNING_POLICY_SLUG` (`release-signing`), `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG` (`go2drive-release`).
- Checklist y comportamiento completo en [`.signpath/README.md`](.signpath/README.md).

Cuando SignPath Foundation apruebe el repositorio:

- Instalar la SignPath GitHub App y vincular el conector GitHub al proyecto; configurar el proyecto (`go2drive`), la Artifact Configuration (`go2drive-release`), la signing policy `release-signing` con aprobación manual y un usuario CI *Submitter* con API token.
- Cargar `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID` en GitHub Actions; ajustar las variables de slugs si hace falta.
- Hacer una release nueva, aprobar la solicitud en SignPath dentro de la hora y verificar con `Get-AuthenticodeSignature .\go2drive-windows-amd64.exe` (`Valid`, firmante SignPath Foundation, `TimeStamperCertificate` presente).
- Actualizar el estado en `README.md`, `docs/*.html`, `CODE_SIGNING.md`, `SPEC.md`, `UPDATES.md`, `AGENTS.md` y `.signpath/README.md` para reflejar la firma activa.
- Probar descarga manual y auto-update en Windows 11 con **Smart App Control** activado sin bloqueos.

## 7. Reglas para agentes y mantenedores

- **No** commitear `bin/`, `dist/`, `.env`, `token.json`, `node_modules` ni claves privadas.
- **No** commitear `UPDATER_ED25519_KEY`; la privada vive solo en GitHub Secrets / gestor de secretos. La pública vive en `internal/update/pubkey.go`.
- **No** reutilizar una versión publicada: si un release ya está publicado o cambió el binario, publicar `X.Y.Z+1`.
- **No** publicar releases desde una PC local cuando SignPath esté activo; el build oficial sale de GitHub Actions.
- **No** borrar el tag ni el Release una vez publicado; si hay un error, publicar una versión nueva.
- Mantener el orden de subida de assets: `.exe`, `SHA256SUMS.txt`, `stable.json`, `stable.json.sig`.
- El canal del updater es `stable`; no agregar `beta` sin actualizar el diseño de [`UPDATES.md`](UPDATES.md).
- El binario `0.1.0` no incluye updater: la primera actualización a `0.2.0` se instala manualmente, una sola vez.

## 8. Problemas comunes

| Síntoma | Solución |
| --- | --- |
| `release:prepare` falla por worktree sucio | Commitear o guardar los cambios; la validación exige árbol limpio en `main`. |
| `release:prepare` falla por tag existente | Elegir una versión nueva; no reutilizar tags/versiones publicadas. |
| `version:check` marca un archivo | Sincronizar la versión en todos los metadatos listados en §2.1; las menciones históricas en docs no se chequean. |
| El build no confirma credenciales OAuth | Exportar `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET` o cargarlos en `.env`. |
| El workflow falla en `stable.json.sig` | Verificar que `UPDATER_ED25519_KEY` sea la semilla Ed25519 de 32 bytes en base64 correspondiente a la pública de `internal/update/pubkey.go`. |
| `frontend/bindings` cambió en CI | Regenerar con `wails3 generate bindings -clean=true -ts -i` y commitear. |
| El `.exe` está bloqueado al compilar | Cerrar el daemon desde la bandeja y reintentar. |
| `releases/latest/download/stable.json` da 404 | El Draft todavía no fue publicado manualmente, o el release más reciente no tiene el asset `stable.json`. |
