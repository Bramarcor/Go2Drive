# Contribuir a Go2Drive

Gracias por tomarte el tiempo. Go2Drive es una aplicación residente para Windows 10/11 escrita en **Go + Wails v3**: intercepta la apertura de documentos ofimáticos locales, los sube a una carpeta de Google Drive y los abre en Google Docs, Sheets o Slides.

Este documento es para personas. Las reglas técnicas que también aplican a agentes de IA están en [`AGENTS.md`](AGENTS.md); el comportamiento funcional está en [`SPEC.md`](SPEC.md).

## Antes de empezar

- Leé [`SPEC.md`](SPEC.md) (qué hace y cómo se comporta) y [`AGENTS.md`](AGENTS.md) (arquitectura, convenciones y restricciones no negociables).
- `SPEC.md` es un documento vivo: si algo no coincide con el código, gana el código. Corregir la spec cuando cambiás comportamiento es parte del aporte.
- Entorno: Windows 10/11 (64 bits), Go 1.26+, Node 20.19+ o 22.12+ (Vite 8), la CLI de Wails `v3.1.0` y el runtime de WebView2.

```powershell
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
wails3 doctor
npm --prefix frontend install
```

- Go2Drive es **solo Windows**: usa Named Pipes, registro (`HKCU`), mutex global y APIs Win32. No hay build funcional para otras plataformas.

## Credenciales de Google

Go2Drive usa un cliente **OAuth Desktop app** y el scope `https://www.googleapis.com/auth/drive.file`. Sin credenciales el login falla con `ErrMissingCredentials` (y forzado, Google devuelve `401 invalid_client`).

1. Creá un proyecto en [Google Cloud Console](https://console.cloud.google.com/).
2. Habilitá **Google Drive API**.
3. Configurá la pantalla de consentimiento (hoy **Google Auth Platform**):
   - **Internal**: solo tu organización Workspace.
   - **External + Testing**: solo usuarios de prueba (máx. 100; el refresh token expira a los 7 días). Si el usuario no está agregado, falla con `403 access_denied`.
   - **External + Production**: cualquier cuenta; recomendado para distribuir.
4. Creá credenciales **OAuth client ID → Desktop app**.
5. Copiá `client_id` y `client_secret` a un `.env` en la raíz (está en `.gitignore`):

```ini
GO2DRIVE_CLIENT_ID=1234567890-abcdef.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxxxxxxxxxxxxxx
```

`wails3 task build` las lee y las embebe con `-ldflags -X`. También podés exportarlas en la sesión o cargar `custom_client_id` / `custom_client_secret` en `config.json` (ver [`SPEC.md` §6.2](SPEC.md#62-esquema-configjson)).

## Flujo de trabajo

1. Abrí un issue antes de un cambio grande, para acordar el alcance y evitar trabajo duplicado.
2. Creá una rama: `git switch -c feat/mi-cambio`.
3. Implementá **un paquete de `internal/` a la vez** y recién después conectalo a `internal/ui/` y `frontend/`.
4. Si tocaste la API del servicio de UI, regenerá los bindings (`wails3 generate bindings`) y commiteá también `frontend/bindings/`.
5. Verificá con los comandos de abajo y abrí el PR explicando el problema y la solución.

## Verificación obligatoria

```powershell
wails3 generate bindings
go vet ./...
go test ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
```

Ese `go build` sirve para comprobar que compila, **no** para distribuir: queda sin credenciales OAuth embebidas y el login falla con `401 invalid_client`. Para un binario real usá `wails3 task build` con `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET` en `.env` o en el entorno.

No ejecutes `wails3 dev` ni dejes el daemon corriendo mientras reemplazás el `.exe`: se bloquea el archivo y la terminal queda ocupada.

## Convenciones de código

- **Go sin CGO.** No agregues dependencias que requieran GCC (`CGO_ENABLED=0` es requisito de build).
- **Errores con contexto.** Nada de `_` en operaciones de red, archivos o registro; logueá en `%LOCALAPPDATA%\Go2Drive\app.log`.
- **Escritura atómica** para `config.json` y `token.json`: archivo `.tmp` en el mismo directorio y `os.Rename`.
- **Frontend minimalista:** Vite + TypeScript vanilla, sin frameworks de UI, variables CSS y soporte claro/oscuro.
- **Windows:** todo bajo `HKCU` y `%LOCALAPPDATA%`. Nunca `HKEY_LOCAL_MACHINE`, `C:\Program Files` ni elevación UAC.
- **Idioma:** textos de UI, mensajes de error y documentación en español.

### Tests

Agregá tests para lógica nueva, especialmente en las áreas con casos borde conocidos:

```powershell
go test ./...                    # todos
go test ./internal/drive/ -v     # un paquete
go test ./internal/processor/ -run TestSingleFileMode -v
```

Buenas coberturas para empezar: cálculo SHA-256 y caché SQLite, conversión de MIME types, escaneo de perfiles `Local State`, cola concurrente con workers, deduplicación de carpetas con `singleflight` e IPC del Named Pipe (ACK después de abrir el archivo).

Paquetes con tests: `auth`, `browser`, `cli`, `config`, `db`, `drive`, `fileicons`, `ipc`, `processor`, `release`, `ui`, `update` y `win32`.

## Documentación

La documentación está organizada en tres niveles, cada uno para un público distinto:

| Nivel | Archivo | Contenido |
| --- | --- | --- |
| Usuario final | [`docs/`](docs/) | Sitio público (GitHub Pages): inicio, guía de uso, descarga y privacidad. |
| Desarrollador | [`README.md`](README.md) | Qué es, cómo funciona por dentro, descarga, configuración, datos locales, problemas y build rápido. |
| Técnico / agentes | [`SPEC.md`](SPEC.md) | Especificación funcional y técnica; documento vivo. |
| Técnico / agentes | [`AGENTS.md`](AGENTS.md) | Reglas de arquitectura y convenciones para agentes de IA y mantenedores. |
| Técnico / agentes | [`RELEASING.md`](RELEASING.md) | Cómo compilar y publicar una versión, distribución, instalador y firma (solo mantenedores). |
| Técnico / agentes | [`UPDATES.md`](UPDATES.md) | Diseño del sistema de actualizaciones y decisiones tomadas. |
| Técnico / agentes | [`PRIVACY.md`](PRIVACY.md) | Política de privacidad canónica (sincronizada con `docs/privacy.html`). |

Si tu cambio altera comportamiento visible, actualizá `SPEC.md` en el mismo PR y, si afecta al usuario final, la página correspondiente de `docs/`. Si cambia la versión, seguí la lista de archivos a sincronizar en [`RELEASING.md`](RELEASING.md).

## Reportar bugs

Incluí siempre:

- Versión de Go2Drive (aparece en `%LOCALAPPDATA%\Go2Drive\app.log` al arrancar).
- Versión de Windows y si el archivo venía de Outlook, Teams, WhatsApp o del Explorador.
- Extracto relevante de `app.log` (y `crash.log` si lo hay).

**No adjuntes** `token.json`, `config.json` sin revisar ni capturas con tu email o rutas personales. Nunca publiques `client_secret` de una app OAuth propia: para reproducir un bug de login alcanza con decir que falla y con el error exacto.
