# Go2Drive

**Abrí un `.docx` desde el Explorador y abrilo en Google Docs, sin subirlo a mano.**

Go2Drive es una aplicación residente para **Windows 10/11** que intercepta documentos ofimáticos locales, los sube a una carpeta organizada de **Google Drive** y los abre en el navegador como **Google Docs, Sheets o Slides**. Vive en la bandeja del sistema, no abre ventanas en el uso diario y no requiere permisos de administrador.

Un solo ejecutable portable (`bin\go2drive.exe`, ~26 MB), escrito en **Go + Wails v3**, con datos aislados por usuario en `%LOCALAPPDATA%\Go2Drive\`.

> **Versión 0.2.1** — actualización automática integrada y pipeline de releases en GitHub Actions.
>
> Sitio y descargas: <https://bramarcor.github.io/Go2Drive/> · [Code signing policy](https://bramarcor.github.io/Go2Drive/code-signing.html) · [Privacidad](https://bramarcor.github.io/Go2Drive/privacy.html)
>
> Documentación técnica completa: [`SPEC.md`](SPEC.md). Reglas para colaboradores y agentes: [`AGENTS.md`](AGENTS.md).
>
> Desarrollado con Antigravity, Claude Code y OpenCode — ver [Créditos](#créditos-y-herramientas).

### Formatos soportados

**Activos por defecto:** `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`.

**Se pueden agregar desde Configuración → Sistema → Extensiones habilitadas** (o `enabled_extensions` en `config.json`): `.csv`, `.ods`, `.odt`, `.odp`, `.rtf`.

Con la conversión a formato Google activa: `.docx`, `.doc`, `.odt` y `.rtf` van a Docs; `.xlsx`, `.xls`, `.csv` y `.ods` a Sheets; `.pptx`, `.ppt` y `.odp` a Slides. Sin conversión, se suben en su formato original. En total se soportan 11 extensiones.

---

## Índice

- [Formatos soportados](#formatos-soportados)
- [Qué es y cómo funciona](#qué-es-y-cómo-funciona)
- [Características](#características)
- [Stack y arquitectura](#stack-y-arquitectura)
- [Requisitos y versiones](#requisitos-y-versiones)
- [Poner el proyecto en marcha](#poner-el-proyecto-en-marcha)
- [Credenciales de Google](#credenciales-de-google)
- [Compilar y distribuir](#compilar-y-distribuir)
- [Tutorial de uso](#tutorial-de-uso)
- [Referencia de `config.json`](#referencia-de-configjson)
- [Datos locales](#datos-locales)
- [Desarrollo y tests](#desarrollo-y-tests)
- [Solución de problemas](#solución-de-problemas)
- [Code signing policy](#code-signing-policy)
- [Privacidad](#privacidad)
- [Estado y limitaciones](#estado-y-limitaciones)
- [Créditos y herramientas](#créditos-y-herramientas)

---

## Qué es y cómo funciona

1. Abrís un documento local desde el Explorador, el menú contextual, "Enviar a" o la línea de comandos.
2. El mismo `.exe` arranca en modo disparador, envía la ruta al daemon por un Named Pipe y termina en milisegundos.
3. El daemon abre el archivo, responde el `ACK`, calcula su SHA-256 y consulta la caché local.
4. Si el archivo es nuevo o cambió, lo sube a Drive; si no cambió, abre la copia existente sin volver a subirlo.
5. El navegador abre el documento con el perfil elegido y, opcionalmente, se copia el enlace o se manda el original a la Papelera.

**Modo archivo único:** mantiene un solo documento en `<carpeta raíz>/<subcarpeta>`, envía el anterior a la papelera de Google Drive y omite historial y deduplicación. Solo permite una subida a la vez.

## Características

- **Un único `.exe` portable**, sin instalador obligatorio, UAC ni `HKEY_LOCAL_MACHINE`.
- **Arranque rápido del disparador**: los argumentos CLI se evalúan antes de Wails, WebView2 o SQLite.
- **Instancia única** con mutex global e IPC por Named Pipe con respuestas `ACK`/`ERR`.
- **Sin subidas duplicadas**: caché por `(SHA-256, nombre, cuenta)` en SQLite.
- **Carpetas por fecha opcionales** (`YYYY-MM-DD`, `YYYY-Www`, `YYYY-MM`) protegidas con `singleflight`.
- **Conversión opcional** a Docs/Sheets/Slides, con fallback automático al formato original.
- **Bandeja nativa**, últimos 5 archivos, pausa de interceptación y notificaciones toast con acciones.
- **Integración real con Windows**: inicio automático, menú contextual, "Enviar a", ProgIDs, AUMID y "Aplicaciones predeterminadas".

## Stack y arquitectura

```
go2drive/
├── main.go                  # CLI temprano → mutex → logger → SQLite → Wails → tray → pipe
├── internal/                # auth, browser, cli, config, db, drive, fileicons, ipc,
│                            # notify, processor, tray, ui, version, win32
├── frontend/                # Vite + TypeScript vanilla + bindings generados
├── build/                   # Iconos, manifiesto, config de Wails, NSIS/MSIX
└── Taskfile.yml             # Pipeline de build (delega a build/<OS>/Taskfile.yml)
```

| Tecnología | Por qué |
| --- | --- |
| **Go** | Binario estático, arranque en milisegundos y concurrencia simple para un daemon residente. |
| **Wails v3** | Usa el WebView2 nativo en lugar de empaquetar Chromium; aporta tray, menús, notificaciones y bindings tipados. |
| **Vite + TypeScript vanilla** | La UI es un formulario: sin framework, bundle mínimo y validación de tipos. |
| **`modernc.org/sqlite`** | SQLite puro en Go, sin CGO ni GCC. |
| **`go-winio`** | Named Pipes idiomáticos con timeouts. |
| **OAuth2 + Drive API v3** | SDK oficial con refresh automático y subida multipart/resumible. |
| **`singleflight`** | Evita crear carpetas duplicadas en subidas concurrentes. |
| **`log/slog` + rotación propia** | Log estructurado de 5 MB con 2 respaldos. |

El detalle de arranque, cola de 3 workers, esquema SQLite, registro de Windows y protocolo IPC está en [`SPEC.md`](SPEC.md).

## Requisitos y versiones

**Para usar el binario:** Windows 10/11 (x64 o ARM64), WebView2 Runtime, internet y una cuenta de Google. Nada más.

**Para desarrollar:**

| Herramienta | Versión |
| --- | --- |
| Go | 1.26+ (`go.mod` fija `1.26.0` y `toolchain go1.27.5`) |
| Wails CLI | `v3.1.0` |
| Node.js / npm | Node 20.19+ o 22.12+ (Vite 8) |
| WebView2 | Runtime reciente |
| `makensis` | Opcional, solo para instalador NSIS |

**Versiones fijadas por el proyecto:** Wails `v3.1.0` · `@wailsio/runtime` `3.1.0` · Vite `8.4.0` · TypeScript `4.9.5` · `modernc.org/sqlite` `v1.63.0` · `go-winio` `v0.6.4` · `x/oauth2` `v0.38.0` · `google.golang.org/api` `v0.317.0`.

Validado con Go `1.27.5`, Node `26.13.0`, npm `11.20.0`, Windows 11 y WebView2 `158.0.4370.45`. Para consultar tu entorno:

```powershell
go version
wails3 version
node --version
go list -m all
go version -m .\bin\go2drive.exe
```

Instalación de la CLI de Wails:

```powershell
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
wails3 doctor
```

## Poner el proyecto en marcha

```powershell
# 1. Clonar
git clone <URL-DEL-REPOSITORIO> go2drive
cd go2drive

# 2. Dependencias
go mod download
cd frontend
npm install          # o `npm ci` para respetar el lockfile
cd ..

# 3. Bindings para el IDE
wails3 generate bindings

# 4. Verificar
go vet ./...
go test ./...

# 5. Primer arranque en desarrollo
wails3 task build DEV=true
.\bin\go2drive.exe
```

Alternativa con hot-reload: `wails3 dev` (queda en primer plano; no usarlo en scripts).

> `wails3 task build` instala dependencias, genera bindings y compila el frontend automáticamente. Si usás `go build` directo, `frontend/dist/` debe existir porque se embebe con `go:embed`.

## Credenciales de Google

Go2Drive usa un cliente **OAuth Desktop app** y el scope `https://www.googleapis.com/auth/drive.file`.

1. Creá un proyecto en [Google Cloud Console](https://console.cloud.google.com/).
2. Habilitá **Google Drive API**.
3. Configurá la pantalla de consentimiento (hoy **Google Auth Platform**):
   - **Internal**: solo tu organización Workspace.
   - **External + Testing**: solo usuarios de prueba (máx. 100; el refresh token expira a los 7 días).
   - **External + Production**: cualquier cuenta; recomendado para distribuir.
4. Creá credenciales **OAuth client ID → Desktop app**.
5. Copiá `client_id` y `client_secret` en un `.env` en la raíz (está en `.gitignore`):

```ini
GO2DRIVE_CLIENT_ID=1234567890-abcdef.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxxxxxxxxxxxxxx
```

`wails3 task build` las lee y las embebe con `-ldflags -X`. También podés exportarlas en la sesión o cargar `custom_client_id` / `custom_client_secret` en `config.json`.

> Sin credenciales, la app no inicia el login (`ErrMissingCredentials`); si se forzara, Google devolvería `401 invalid_client`. Con la app en Testing y el usuario no agregado, falla con `403 access_denied`.

## Compilar y distribuir

### Build de producción

```powershell
$env:GO2DRIVE_CLIENT_ID     = "1234567890-abcdef.apps.googleusercontent.com"
$env:GO2DRIVE_CLIENT_SECRET = "GOCSPX-xxxxxxxxxxxxxxxx"
wails3 task build
```

Con `.env` alcanza con:

```powershell
wails3 task build
```

Salida: **`bin\go2drive.exe`** (~26 MB). El pipeline ejecuta `go mod tidy`, instala el frontend, genera bindings e iconos, crea el `.syso` y compila con `-tags production -trimpath -ldflags="-w -s -H windowsgui"` más las credenciales.

### Otras variantes

```powershell
wails3 task build DEV=true          # desarrollo, sin optimizaciones
wails3 task build ARCH=arm64        # ARM64
wails3 task run                     # ejecutar el binario compilado
```

### Compilación directa con Go

Requiere `frontend/dist/` y no embebe credenciales:

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS        = "windows"
$env:GOARCH      = "amd64"
go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
```

### Release y repositorio

El proceso completo de bump de versión, notas por versión, `wails3 task release:prepare VERSION=X.Y.Z`, tag `vX.Y.Z`, workflow de GitHub Actions y publicación manual del Draft está en [`RELEASING.md`](RELEASING.md). Cada `release-notes/vX.Y.Z.md` debe enlazar la [Code signing policy](https://bramarcor.github.io/Go2Drive/code-signing.html).

```powershell
wails3 task version:check
wails3 task release:prepare VERSION=0.2.0
```

### Instalador y firma (opcional)

```powershell
wails3 task windows:package INSTALL_SCOPE=user   # NSIS por usuario, sin UAC
wails3 task windows:package INSTALL_SCOPE=machine
wails3 setup signing
wails3 task windows:sign
```

El instalador queda en `bin\go2drive-<arch>-installer.exe` y requiere `makensis`. Los metadatos de producto (`Bramarcor`, `Go2Drive`, `com.bramarcor.go2drive`) están definidos en `build\config.yml`; si los cambiás, regenerá los assets con `wails3 task common:update:build-assets`.

### Compartir el `.exe`

El binario lleva las credenciales de la **aplicación**, no tu cuenta. Cada usuario inicia sesión con su propia cuenta y genera su propio `token.json`; tu Drive no es accesible para él. La app en **Production** permite cualquier cuenta; en **Testing** solo los usuarios de prueba y con re-login semanal. Todos comparten la cuota del proyecto OAuth.

Las releases oficiales publicadas hasta `v0.2.1` no llevan firma Authenticode: SmartScreen o Smart App Control pueden mostrar advertencias. La firma de código con **SignPath Foundation** está pendiente de aprobación (ver [Code signing policy](#code-signing-policy)); los builds locales (`wails3 task build`, `release:prepare`) tampoco se firman.

### Verificación antes de commitear

```powershell
wails3 generate bindings
go vet ./...
go test ./...
```

## Tutorial de uso

### Primer arranque

1. Ejecutá `bin\go2drive.exe`.
2. Se crea `%LOCALAPPDATA%\Go2Drive\`, se registra la integración con Windows y se abre el navegador para vincular la cuenta.
3. Autorizá el scope `drive.file`; al terminar, la pestaña muestra "Go2Drive vinculado correctamente".
4. El icono aparece en la bandeja. Cerrar la ventana de configuración **no** cierra el daemon: solo la oculta.

> Con `--minimized` y sin sesión, el login no se abre solo: abrí la configuración desde el tray y pulsá **Vincular cuenta**.

### Formas de abrir un documento

| Camino | Cómo |
| --- | --- |
| Menú contextual | Clic derecho → **Abrir con Go2Drive** |
| "Enviar a" | Clic derecho → **Enviar a** → **Abrir con Go2Drive** |
| Línea de comandos | `.\bin\go2drive.exe "C:\ruta\documento.docx"` |
| Programa predeterminado | Doble clic (requiere confirmar la asociación en Windows) |

### Bandeja del sistema

| Ítem | Acción |
| --- | --- |
| Clic izquierdo / doble clic | Abre o enfoca la configuración |
| Últimos archivos | Los 5 documentos recientes; abre su enlace en Drive |
| Pausar interceptación | Suspende el procesamiento (no persiste al reiniciar) |
| Salir | Cierra pipe, cola, SQLite y el proceso |

### Ventana de configuración

Los cambios se guardan solos ~300 ms después de la última edición.

**Cuenta:** estado, email, *Vincular/Cambiar cuenta*, *Cerrar sesión* (revoca el token) y *Pausar interceptación*.

**Destino en Drive:** nombre de la carpeta raíz y subcarpetas por fecha (diaria `2026-11-27`, semanal `2026-W48`, mensual `2026-11`).

**Comportamiento y formatos:**

- **Modo archivo único** + nombre de subcarpeta (default `Archivo actual`).
- **Formato original** (default) o **convertir siempre a Google**.
- **Convertir automáticamente `.doc`, `.xls`, `.ppt`** (default activo).
- Al reabrir un archivo modificado: **crear copia nueva** (default) o **sobrescribir**.
- **Copiar enlace al portapapeles** y **mover el original a la Papelera** (default off).

**Sistema, extensiones y navegador:**

- Navegador/perfil detectado (Chrome, Edge, Brave) o predeterminado del sistema.
- **Iniciar con Windows**, **menú contextual**, **"Enviar a"** (default on) y botón de aplicaciones predeterminadas.
- 11 extensiones disponibles; por defecto `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`.
- **Limpiar historial**, **abrir carpeta de datos** y **restablecer integración** (con opción de borrar datos).

### CLI

```powershell
.\bin\go2drive.exe                    # daemon (abre login si no hay sesión)
.\bin\go2drive.exe --minimized        # daemon silencioso
.\bin\go2drive.exe "C:\ruta\doc.docx" # disparador
.\bin\go2drive.exe --uninstall        # quitar integración de Windows
.\bin\go2drive.exe --version          # muestra la versión y sale
.\bin\go2drive.exe --self-test        # autodiagnóstico aislado sin UI
```

`--uninstall` pide confirmación para borrar `%LOCALAPPDATA%\Go2Drive`, no borra tus archivos de Drive ni el `.exe`. `--version` y `--self-test` son acciones rápidas: no inicializan Wails ni el daemon, y `--self-test` trabaja en un directorio temporal sin tocar tus datos.

## Referencia de `config.json`

Ubicación: `%LOCALAPPDATA%\Go2Drive\config.json`. Se escribe de forma atómica.

| Clave | Default | Descripción |
| --- | --- | --- |
| `root_folder_name` | `"Go2Drive"` | Carpeta raíz en Drive. |
| `root_folder_id` | `""` | ID resuelto de la carpeta raíz (automático). |
| `date_subfolders_enabled` | `false` | Activa subcarpetas por fecha. |
| `date_subfolder_mode` | `"monthly"` | `daily`, `weekly` o `monthly`. |
| `convert_to_google_format` | `false` | Convertir siempre a Docs/Sheets/Slides. |
| `auto_convert_legacy_formats` | `true` | Convertir `.doc`, `.xls`, `.ppt`. |
| `overwrite_modified_files` | `false` | Sobrescribir al reabrir un archivo modificado. |
| `single_file_mode` | `false` | Modo archivo único. |
| `single_file_folder_name` | `"Archivo actual"` | Subcarpeta del modo archivo único. |
| `enabled_extensions` | 6 de Office | Extensiones interceptadas (11 posibles). |
| `browser_binary_path` | `""` | Navegador; vacío = predeterminado del sistema. |
| `browser_profile_dir` | `""` | Perfil de Chromium. |
| `copy_link_to_clipboard` | `false` | Copiar el enlace al portapapeles. |
| `trash_local_after_upload` | `false` | Enviar el original a la Papelera. |
| `start_with_windows` | `true` | Crear el valor `Run` de `HKCU`. |
| `context_menu_enabled` | `true` | Registrar "Abrir con Go2Drive". |
| `sendto_shortcut_enabled` | `true` | Crear el acceso de "Enviar a". |
| `custom_client_id` | `""` | Sobreescribe el `client_id` embebido. |
| `custom_client_secret` | `""` | Sobreescribe el `client_secret` embebido. |
| `auto_check_updates` | `true` | Buscar actualizaciones automáticamente. |
| `update_channel` | `"stable"` | Canal de actualizaciones (`stable`). |

## Datos locales

| Archivo | Contenido |
| --- | --- |
| `config.json` | Preferencias. |
| `history.db` (+ `-wal`, `-shm`) | Historial y caché anti-duplicados. |
| `token.json` | Token OAuth y email. **No compartir.** |
| `app.log` (+ `.1`, `.2`) | Log rotativo de 5 MB con 2 respaldos. |
| `crash.log` | Pánicos de runtime. |
| `app.ico` / `icons\` | Iconos de la app y por tipo de archivo. |

Para empezar de cero: **Limpiar historial** o cerrar la app, borrar la carpeta y volver a vincular la cuenta.

## Desarrollo y tests

Si querés contribuir, el flujo completo (setup, verificación obligatoria y convenciones) está en [`CONTRIBUTING.md`](CONTRIBUTING.md).

```powershell
go test ./...                    # todos
go test ./internal/drive/ -v     # un paquete
go test ./internal/processor/ -run TestSingleFileMode -v
```

Tests en `auth`, `browser`, `cli`, `config`, `db`, `drive`, `fileicons`, `ipc`, `processor`, `ui` y `win32`.

Convenciones principales: Go sin CGO, errores con contexto, escritura atómica de `config.json`/`token.json`, un paquete a la vez y bindings regenerados al cambiar la API de UI. El resto está en [`AGENTS.md`](AGENTS.md).

## Solución de problemas

| Síntoma | Causa / solución |
| --- | --- |
| `401 invalid_client` | Build sin credenciales. Recompilá con `GO2DRIVE_CLIENT_ID`/`SECRET` o cargá las custom en `config.json`. |
| `403 access_denied` | App en Testing y usuario no agregado, o app externa sin publicar. |
| No aparece "Abrir con Go2Drive" | Extensión deshabilitada o caché del Explorador. Guardá la config y reiniciá Explorer. |
| El disparador no hace nada | Daemon caído o pipe ocupado. Revisá `app.log`; el disparador intenta levantarlo. |
| La sesión expiró | Token revocado o vencido. Se borra `token.json` y se relanza el login. |
| No sube un archivo | Extensión deshabilitada, 0 bytes, temporal (`~$*`, `.part`) o bloqueado por antivirus. |
| Se duplica al reabrir un archivo | Comportamiento por defecto. Activá **Sobrescribir**. |
| En modo único se ignora un archivo | Ya hay otra subida en curso. Esperá y volvé a abrirlo. |
| No aparecen los toasts | Notificaciones de Windows o "No molestar" desactivados. |
| La ventana está en blanco | Falta `frontend/dist` o falló Vite. Recompilá y revisá `app.log`. |
| Quedó una instancia colgada | Tray → **Salir**, `--uninstall` o Administrador de tareas. |

## Code signing policy

**Free code signing provided by SignPath.io, certificate by SignPath Foundation.**

Sitios oficiales: [SignPath.io](https://about.signpath.io) · [SignPath Foundation](https://signpath.org).

- **Estado:** alta del proyecto en SignPath Foundation pendiente de aprobación. La integración ya está preparada en `.github/workflows/release.yml` + `.signpath/artifact-configuration.xml`, pero permanece apagada hasta cargar `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`: sin ambos secretos el workflow publica sin firmar; con ambos firma con Authenticode + timestamp RFC 3161 después de compilar y antes de generar `SHA256SUMS.txt` y `stable.json`/`.sig` (ver [`.signpath/README.md`](.signpath/README.md)).
- **Alcance:** solo `go2drive-windows-amd64.exe` compilado en `windows-latest` desde este repositorio. No se firman builds locales ni forks.
- **Roles:** Authors/Committers, Reviewers y Approvers: [Bramarcor](https://github.com/Bramarcor) (mantenedor único, MFA activo en GitHub y SignPath). Cada release requiere aprobación manual de la solicitud de firma.
- **Verificación:** `Get-AuthenticodeSignature .\go2drive-windows-amd64.exe` debe devolver `Status: Valid`, firmante **SignPath Foundation** y `TimeStamperCertificate` presente. El hash SHA-256 debe coincidir con `SHA256SUMS.txt` y `stable.json`, cuyo manifest además está firmado con Ed25519.
- **Política completa:** [`CODE_SIGNING.md`](CODE_SIGNING.md) · <https://bramarcor.github.io/Go2Drive/code-signing.html> (enlazada también en la [página de descarga](https://bramarcor.github.io/Go2Drive/download.html) y en las notas de cada release nueva).

## Privacidad

Go2Drive solo se comunica por red con la API de Google Drive de la cuenta del usuario (scope `drive.file`, únicamente al subir los archivos elegidos) y con GitHub Releases para consultar/descargar actualizaciones. Guarda configuración, historial y token en `%LOCALAPPDATA%\Go2Drive\`; no tiene telemetría, analítica ni publicidad. Detalle completo en [`PRIVACY.md`](PRIVACY.md) · <https://bramarcor.github.io/Go2Drive/privacy.html>.

## Estado y limitaciones

| Área | Estado |
| --- | --- |
| Hitos 1-4: esqueleto, IPC/tray, OAuth2/Drive, Windows/toasts, UI y desinstalación | ✅ Implementado |
| Release `0.1.0` con build de producción | ✅ Implementado (build local verificado) |
| Canal de actualizaciones (feed firmado, UI/tray y swap in-place) | ✅ Implementado ([`UPDATES.md`](UPDATES.md)) |
| GitHub público, licencia MIT y metadatos definitivos | ✅ Implementado |
| Pipeline de releases en GitHub Actions (`version:check`, `release:prepare`, `release.yml`) | ✅ Implementado y validado (Hito 4): `v0.2.0` y `v0.2.1` publicados; auto-actualización `0.2.0 → 0.2.1` verificada |
| Sitio GitHub Pages, Code signing policy y política de privacidad | ✅ Publicados en `docs/` (<https://bramarcor.github.io/Go2Drive/>) |
| Firma OSS con Authenticode (SignPath Foundation) | 🚧 Sitio, requisitos e integración de workflow listos (apagada); alta en SignPath pendiente de aprobación (Hito 5, [`UPDATES.md`](UPDATES.md)) |

Limitaciones: solo Windows, una cuenta a la vez, cola en memoria, sin vigilancia de carpetas, sin historial en la UI y UI solo en español.

Próximos pasos: completar el alta en SignPath Foundation y cargar los secretos para activar la firma Authenticode ya integrada en el workflow (Hito 5 de [`UPDATES.md`](UPDATES.md)), persistir la cola, múltiples cuentas, vigilancia de carpetas, historial en la UI e i18n.

## Créditos y herramientas

El proyecto se construyó en distintas etapas:

| Etapa | Herramienta |
| --- | --- |
| Hitos 1 y 2: esqueleto, IPC, tray, OAuth2 y motor de Google Drive | **Antigravity** |
| Hito 3: integración con Windows, notificaciones y perfiles de navegador | **Claude Code** |
| Hito 4 en adelante: release, documentación y mantenimiento | **OpenCode** y **Claude Code** |

El trabajo asistido por IA se realizó con el modelo **DeepSeek V4.1 Flash 1017** en modo de pensamiento **high**.

---

**Documentación:** [`SPEC.md`](SPEC.md) (especificación técnica) · [`AGENTS.md`](AGENTS.md) (reglas de desarrollo) · [`RELEASING.md`](RELEASING.md) (proceso de release) · [`UPDATES.md`](UPDATES.md) (sistema de actualizaciones).
**Licencia:** [MIT](LICENSE) © 2026 Bramarcor.
