# Go2Drive

Aplicación de escritorio residente para **Windows 10/11** que intercepta documentos ofimáticos locales (Word, Excel, PowerPoint y formatos abiertos) y los abre automáticamente en **Google Docs, Sheets o Slides**, subiéndolos antes a una carpeta organizada de **Google Drive**.

Escrita en **Go + Wails v3**, vive en la bandeja del sistema y no interrumpe el flujo de trabajo: sin ventanas emergentes, sin diálogos de subida y sin permisos de administrador. Un único ejecutable portable para toda la integración.

> **Estado:** desarrollo temprano. Los hitos 1 (esqueleto, IPC, System Tray) y 2 (OAuth2 y motor de subida a Drive) están implementados. La UI de configuración y la integración profunda con Windows están pendientes — ver [Estado del proyecto](#estado-del-proyecto).

---

## Tabla de contenidos

- [Cómo funciona](#cómo-funciona)
- [Características](#características)
- [Estado del proyecto](#estado-del-proyecto)
- [Arquitectura](#arquitectura)
- [Requisitos](#requisitos)
- [Compilación y ejecución](#compilación-y-ejecución)
- [Configuración de Google Cloud](#configuración-de-google-cloud)
- [Uso](#uso)
- [Archivos y datos locales](#archivos-y-datos-locales)
- [Flujo de procesamiento de un archivo](#flujo-de-procesamiento-de-un-archivo)
- [Desarrollo y pruebas](#desarrollo-y-pruebas)
- [Solución de problemas](#solución-de-problemas)
- [Documentación](#documentación)

---

## Cómo funciona

Go2Drive se registra como manejador de apertura para las extensiones habilitadas (menú contextual, "Enviar a" o programa predeterminado). Cuando abrís un documento:

1. El mismo `Go2Drive.exe` arranca en **modo disparador**, envía la ruta por un *Named Pipe* al daemon residente y termina en milisegundos.
2. El **daemon** (sin ventana, en el System Tray) lee el archivo, calcula su SHA-256, decide si ya existe en Drive y lo sube a la carpeta configurada.
3. El documento se abre en el navegador directamente como Google Docs/Sheets/Slides (o en su formato original si la conversión no aplica).
4. Si el archivo venía de Outlook, Teams o WhatsApp, el daemon responde el `ACK` **solo después de tomar el descriptor del archivo**, para que la app de origen no borre el adjunto temporal antes de leerlo.

Todo ocurre en segundo plano. La configuración se abre desde el ícono de la bandeja o haciendo doble clic sobre cualquier documento no asociado.

## Características

- **Un solo binario, sin instalador ni UAC.** Datos aislados por usuario en `%LOCALAPPDATA%\Go2Drive\`.
- **Arranque ultrarrápido.** La ruta CLI se evalúa antes de inicializar Wails, WebView2 o SQLite; el proceso disparador dura ~15 ms.
- **Instancia única** garantizada con un mutex global de Windows (`Global\Go2DriveSingleInstanceMutex`).
- **IPC por Named Pipe** (`\\.\pipe\Go2DrivePipe`) con protocolo JSON, respuestas `ACK`/`ERR` y autoarranque del daemon si no está corriendo.
- **Sin subidas duplicadas.** Caché local por `(SHA-256, nombre, cuenta)` en SQLite; los archivos ya subidos se abren directo desde Drive, y si cambiás el nombre se sube y abre una copia nueva.
- **Carpetas por fecha opcionales** (`YYYY-MM-DD`, `YYYY-Www`, `YYYY-MM`), protegidas con `singleflight` para no crear duplicados en subidas concurrentes.
- **Conversión opcional** a formato Google Docs/Sheets/Slides, con *fallback* automático al formato original si Drive rechaza la conversión por límites de tamaño o complejidad.
- **Resiliencia:** filtros de archivos temporales (`~$*`, `.tmp`, `.part`, `.crdownload`, 0 bytes), reintentos ante archivos bloqueados, detección de `invalid_grant`, chequeo rápido de conectividad y cola FIFO con 3 workers.
- **Comportamiento configurable:** sobrescribir o crear copia al reabrir un archivo modificado, copiar el enlace al portapapeles y enviar el original a la Papelera tras subirlo.
- **Modo archivo único:** mantiene un solo documento en una subcarpeta configurable de Drive y envía el anterior a la papelera de Google Drive. Omite SHA-256 e historial, y solo permite una subida a la vez.
- **Bandeja del sistema nativa de Wails v3**, con pausa de la interceptación y ventana de configuración creada de forma diferida (bajo consumo en reposo).

## Estado del proyecto

| Hito | Alcance | Estado |
| --- | --- | --- |
| **1** | Esqueleto Wails v3, detección temprana de `os.Args`, Named Pipe con `ACK`, mutex global, System Tray nativo y ventana de configuración diferida con hook `WindowClosing` | ✅ Implementado |
| **2** | OAuth2 loopback, manejo de `invalid_grant`, SQLite WAL, SHA-256, `singleflight` para carpetas por fecha, subida multipart/resumable y fallback de conversión | ✅ Implementado |
| **3** | Integración Windows: registro `HKCU`, acceso directo en "Enviar a", `AUMID` + notificaciones toast de Wails v3, escáner de perfiles Chromium | 🚧 Pendiente |
| **4** | Frontend de 4 pestañas, bindings generados, rutina `--uninstall` completa y empaquetado final | 🚧 Pendiente |

> **Retomar acá:** el estado de la última sesión (credenciales OAuth embebidas,
> build distribuible y pasos que faltan) está en [`PENDIENTES.md`](PENDIENTES.md).

Detalle del estado actual del código:

- Ya funcionan la subida a Drive, la apertura en el navegador, el portapapeles, el envío a la Papelera (`SHFileOperationW`) y la pausa desde la bandeja.
- El submenú **"Últimos archivos"** del tray existe, pero todavía no se rellena con el historial.
- Las notificaciones se registran en el log; falta conectarlas al servicio de notificaciones de Wails v3.
- El frontend sigue siendo la plantilla de Wails: la ventana de configuración abre en blanco.
- `--uninstall` solo envía `CMD_QUIT` al daemon; aún no limpia claves de registro ni accesos directos.

## Arquitectura

```
go2drive/
├── main.go                    # Entrada: evalúa os.Args y decide CLI vs. daemon
├── Taskfile.yml               # Pipeline de build (delegado a build/<OS>/Taskfile.yml)
├── build/                     # Assets de empaquetado, iconos, manifiesto, config Wails
├── frontend/                  # HTML/CSS/TS con Vite (plantilla, pendiente de UI real)
│   ├── src/main.ts
│   ├── index.html
│   └── public/
└── internal/
    ├── auth/                  # OAuth2 loopback, tokens, invalid_grant, cola de onboarding
    ├── browser/               # Apertura del navegador/perfil y construcción de URLs de Drive
    ├── cli/                   # Parseo temprano de argumentos (archivo, --minimized, --uninstall)
    ├── config/                # config.json con guardado atómico, rutas y logger rotativo
    ├── db/                    # SQLite (modernc.org/sqlite) en WAL e historial de subidas
    ├── drive/                 # Hash, carpetas, singleflight, subida y conversión a Google
    ├── ipc/                   # Servidor/cliente del Named Pipe y protocolo ACK/ERR
    ├── processor/             # Cola FIFO, worker pool (3), filtros, reintentos y post-acciones
    ├── tray/                  # System Tray y ventana de configuración bajo demanda
    └── win32/                 # Mutex global, portapapeles, Papelera y lanzamiento de procesos
```

Principios de diseño:

- **`main.go` no contiene lógica de negocio.** Orquesta paquetes y registra callbacks.
- **Los paquetes de `internal/` son independientes** y tienen tests unitarios propios.
- **La UI nunca bloquea al daemon.** La ventana se crea solo cuando el usuario la pide y cerrarla la oculta (`WindowClosing` + `Hide` + `e.Cancel()`).
- **Nada escribe fuera de `HKCU` ni de `%LOCALAPPDATA%`.** Sin elevación UAC.
- **CGO deshabilitado.** Todo el stack (incluido SQLite con `modernc.org/sqlite`) compila de forma pura.

## Requisitos

- **Windows 10/11** (x64). La app usa Named Pipes, mutex global y APIs Win32.
- **Go 1.26+** (ver `go.mod`).
- **Wails v3 CLI** (`wails3`) instalado y en el `PATH`.
- **Node.js + npm** para compilar el frontend con Vite (el build de Wails lo invoca automáticamente).
- **WebView2 Runtime** (incluido de serie en Windows 11 y en la mayoría de Windows 10).
- Para generar el instalador NSIS: `makensis` (opcional).

## Compilación y ejecución

### Build completo (recomendado)

```bash
# Compila frontend, genera assets e íconos y produce bin/go2drive.exe
wails3 task build

# Variante para desarrollo (sin optimizaciones, logs de debug)
wails3 build DEV=true
```

El binario queda en `bin/go2drive.exe`. El Taskfile se encarga del frontend (`npm install` + Vite), de los íconos y del manifiesto de Windows con `requestedExecutionLevel level="asInvoker"`.

### Compilación directa con Go

Útil para verificar que el backend compila sin dependencias de CGO:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/Go2Drive.exe .
```

Si además querés embeber credenciales de Google OAuth:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build \
  -ldflags "-H windowsgui \
    -X go2drive/internal/auth.defaultClientID=TU_CLIENT_ID.apps.googleusercontent.com \
    -X go2drive/internal/auth.defaultClientSecret=TU_CLIENT_SECRET" \
  -o bin/Go2Drive.exe .
```

> El frontend se embebe con `//go:embed all:frontend/dist`, así que `frontend/dist/` debe existir antes de compilar directamente con `go build`. `wails3 task build` lo genera por vos.

### Distribuir el binario (compartirlo con otra persona)

El `client_id` / `client_secret` de Google identifican a **la aplicación**, no a la persona: son los mismos para todos los usuarios y no son datos de tu cuenta. Cada usuario igual inicia sesión con su propia cuenta de Google y obtiene su propio `token.json`. Por eso, para que un `.exe` funcione en otra máquina sin configurar nada, las credenciales tienen que estar **embebidas en el binario al compilar**:

```powershell
$env:GO2DRIVE_CLIENT_ID     = "598156484933-xxxx.apps.googleusercontent.com"
$env:GO2DRIVE_CLIENT_SECRET = "GOCSPX-xxxx"
wails3 task build
```

También podés dejarlas en un `.env` en la raíz del repo (está en `.gitignore`), y `wails3 task build` las toma solo:

```ini
GO2DRIVE_CLIENT_ID=598156484933-xxxx.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxx
```

`wails3 task build` toma esas dos variables de entorno y las pasa como `-X` al linker; si no están definidas, imprime una advertencia y el binario queda sin credenciales (el login mostraría `Error 401: invalid_client`). El binario resultante se puede copiar tal cual: en la primera ejecución crea `%LOCALAPPDATA%\Go2Drive\config.json` con esos campos vacíos y usa las credenciales embebidas.

Antes de repartirlo, revisá la [pantalla de consentimiento](https://console.cloud.google.com/apis/credentials/consent):

| Estado de la app | Quién puede loguearse |
| --- | --- |
| **Testing** (Externo) | Solo los usuarios de prueba que agregues a mano (máx. 100) |
| **En producción** (Externo) | Cualquier cuenta de Google; requiere verificación si usás scopes sensibles (`drive.file` normalmente no la exige) |
| **Interno** (Workspace) | Solo cuentas de tu organización |

Si tu colega recibe `Error 401: invalid_client`, el binario se compiló sin credenciales. Si recibe `Error 403: access_denied`, falta agregarlo como usuario de prueba o publicar la app.

Alternativa sin recompilar: que cada máquina cargue sus credenciales en `custom_client_id` / `custom_client_secret` de `%LOCALAPPDATA%\Go2Drive\config.json`.

### Ejecutar

```bash
# Modo daemon (ventana de configuración si no hay sesión iniciada)
./bin/go2drive.exe

# Modo daemon minimizado (sin ventana; ideal para inicio con Windows)
./bin/go2drive.exe --minimized

# Modo disparador: envía un archivo al daemon y sale
./bin/go2drive.exe "C:\ruta\documento.docx"

# Desinstalación lógica: pide al daemon que se cierre
./bin/go2drive.exe --uninstall
```

`wails3 dev` queda reservado para desarrollo manual: levanta Vite con hot-reload y ejecuta el daemon en primer plano. **No lo uses en scripts automatizados**, porque el proceso no termina solo.

## Configuración de Google Cloud

Go2Drive usa el scope mínimo `https://www.googleapis.com/auth/drive.file`, que limita el acceso a los archivos y carpetas que la propia app crea o abre.

1. Creá un proyecto en [Google Cloud Console](https://console.cloud.google.com/).
2. Habilitá **Google Drive API**.
3. Configurá la pantalla de consentimiento OAuth (tipo *Interno* para Google Workspace o *Externo/Producción* para uso general).
4. Creá credenciales de tipo **OAuth client ID → Desktop app**.
5. Copiá `client_id` y `client_secret`, y usalos de una de estas formas:
   - Exportando `GO2DRIVE_CLIENT_ID` / `GO2DRIVE_CLIENT_SECRET` antes de `wails3 task build` (recomendado si vas a compartir el `.exe`), o
   - Embebidos a mano con `-ldflags -X ...` (ver arriba), o
   - Editando `custom_client_id` / `custom_client_secret` en `%LOCALAPPDATA%\Go2Drive\config.json` (solo esa máquina).

En el primer uso, la app abre el navegador con un flujo *loopback* (`http://127.0.0.1:<puerto>/callback`). El token se guarda en `token.json` y se renueva automáticamente. Si Google devuelve `invalid_grant`, el token se elimina y se relanza el login; los archivos en cola se procesan al terminar.

## Uso

### Menú de la bandeja

- **Abrir configuración** — clic izquierdo, doble clic o ítem del menú.
- **Últimos archivos** — submenú con los 5 documentos recientes (pendiente de conexión al historial).
- **Pausar interceptación** — ignora temporalmente los archivos que lleguen por el pipe.
- **Salir** — cierra el Named Pipe, SQLite y termina el proceso ordenadamente.

### Protocolo del Named Pipe

| Elemento | Valor |
| --- | --- |
| Endpoint | `\\.\pipe\Go2DrivePipe` |
| Mensajes | JSON: `{"type":"open_file","path":"C:\\...\\doc.docx"}` o `{"type":"command","command":"CMD_SHOW_CONFIG"}` |
| Respuestas | `{"status":"ACK"}` o `{"status":"ERR","error":"..."}` |
| Comandos | `CMD_SHOW_CONFIG`, `CMD_QUIT` |
| Timeouts | Dial 200 ms · Abrir archivo 15 s · Comando 3 s · Reintento de arranque 5 s |

Si el daemon no responde al conectar, el disparador lanza una instancia hija con `--minimized` y reintenta cada 100 ms durante hasta 5 segundos.

## Archivos y datos locales

Todo se guarda en `%LOCALAPPDATA%\Go2Drive\`:

| Archivo | Contenido |
| --- | --- |
| `config.json` | Preferencias del usuario (escritura atómica vía `.tmp` + `os.Rename`). |
| `history.db` | SQLite en modo WAL con el historial de subidas y la caché anti-duplicados. |
| `token.json` | Token OAuth de la cuenta vinculada. |
| `app.log` | Log rotativo (máx. 5 MB, 2 respaldos). |

### `config.json` por defecto

```json
{
  "root_folder_name": "Go2Drive",
  "root_folder_id": "",
  "date_subfolders_enabled": false,
  "date_subfolder_mode": "monthly",
  "convert_to_google_format": false,
  "auto_convert_legacy_formats": true,
  "overwrite_modified_files": false,
  "single_file_mode": false,
  "single_file_folder_name": "Archivo actual",
  "enabled_extensions": [".docx", ".doc", ".xlsx", ".xls", ".pptx", ".ppt"],
  "browser_binary_path": "",
  "browser_profile_dir": "",
  "copy_link_to_clipboard": false,
  "trash_local_after_upload": false,
  "start_with_windows": true,
  "context_menu_enabled": true,
  "sendto_shortcut_enabled": true,
  "custom_client_id": "",
  "custom_client_secret": ""
}
```

### Esquema de `history.db`

```sql
CREATE TABLE IF NOT EXISTS uploaded_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sha256 TEXT NOT NULL,
    account_email TEXT NOT NULL,
    file_name TEXT NOT NULL,
    original_ext TEXT NOT NULL,
    file_size INTEGER NOT NULL,
    target_folder_id TEXT NOT NULL,
    drive_file_id TEXT NOT NULL,
    web_view_link TEXT NOT NULL,
    converted INTEGER NOT NULL DEFAULT 0,
    uploaded_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(sha256, account_email, file_name)
);
```

Índices por `(sha256, account_email)`, `(file_name, target_folder_id, account_email)` y `uploaded_at DESC`. Conexión con `SetMaxOpenConns(1)` y `PRAGMA busy_timeout=5000` para serializar escrituras.

## Flujo de procesamiento de un archivo

1. **Validación:** extensión habilitada, filtros de temporales/0 bytes y lectura del archivo con reintentos (3 × 300 ms). Recién entonces se envía el `ACK`.
2. **Sesión:** si no hay token válido, el archivo queda retenido en cola mientras se abre el OAuth loopback; al completarse el login se procesa solo.
3. **Huella digital:** SHA-256 + `account_email`.
4. **Caché anti-duplicados:** si `(sha256, nombre, cuenta)` ya existe, se omite la subida y se abre el `web_view_link` guardado; si el mismo contenido aparece con otro nombre, se trata como archivo nuevo y se sube aparte. Si el contenido cambió pero coincide `(nombre, carpeta, cuenta)`, se sobrescribe o se crea una copia según `overwrite_modified_files`.
5. **Carpeta destino:** verifica que la carpeta raíz exista y no esté en la papelera (si falta, la recrea) y resuelve la subcarpeta de fecha con `singleflight`.
6. **Subida:** multipart (< 5 MB) o resumable (≥ 5 MB), con conversión opcional y *fallback* al formato original si Drive rechaza la conversión.
7. **Post-acciones:** abre la URL con `?authuser=<email>`, copia el enlace al portapapeles y/o mueve el original a la Papelera, según la configuración.

> **Modo archivo único:** cuando `single_file_mode` está activo, los pasos 3, 4 y el registro en `history.db` se omiten. El archivo se sube a `<carpeta raíz>/<single_file_folder_name>`, se listan los archivos previos de esa subcarpeta y se envían a la papelera de Drive después de crear el nuevo. Si ya hay una subida en curso, el archivo recién abierto se descarta con un aviso.

## Desarrollo y pruebas

Antes de dar un cambio por terminado, el pipeline de verificación es:

```bash
wails3 generate bindings   # cuando se expongan servicios al frontend
go vet ./...
go test ./...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/Go2Drive.exe .
```

Tests unitarios disponibles por paquete: `config`, `db`, `drive` (hash, MIME, fechas), `auth`, `browser`, `cli`, `ipc`, `processor`, `win32` (mutex). Correlos con `go test ./...` o en detalle con `go test ./internal/drive/ -v`.

Convenciones del proyecto:

- Go puro, **sin CGO** (`CGO_ENABLED=0`) y sin dependencias que requieran GCC.
- Errores siempre con contexto y logueados en `app.log`; nada de `_` en red, archivos o registro.
- Escritura atómica de `config.json` y `token.json`.
- Frontend en HTML/CSS/TS limpio, sin frameworks pesados.
- Nuevos módulos de `internal/` se implementan y testean **antes** de conectarlos a `main.go` o al frontend.

## Solución de problemas

| Síntoma | Causa probable / solución |
| --- | --- |
| El disparador no hace nada | El daemon no está corriendo o el pipe está ocupado. Revisá `app.log`; el disparador intenta levantar el daemon automáticamente. |
| "Tu sesión de Google expiró" | El token fue revocado o expiró. Volvé a iniciar sesión desde la bandeja; `token.json` se elimina y se relanza el flujo. |
| El archivo no se sube | Extensión no habilitada, archivo de 0 bytes, temporal de Office (`~$*`) o bloqueado por antivirus. Ver `app.log`. |
| Se crea otra copia al reabrir un archivo modificado | Comportamiento por defecto. Activá `overwrite_modified_files` en la configuración. |
| Google rechaza la conversión | La app reintenta automáticamente sin convertir; el aviso aparece en el log (toast pendiente, Hito 3). |
| La ventana de configuración está vacía | Esperado: el frontend aún es la plantilla de Wails (Hito 4). |
| Quedó una instancia colgada | `./bin/go2drive.exe --uninstall` o cerrala desde el menú **Salir** de la bandeja. |

## Documentación

- [`SPEC.md`](SPEC.md) — especificación funcional y técnica completa: alcance, stack, flujos, esquemas, integración Windows y plan por hitos.
- [`AGENTS.md`](AGENTS.md) — reglas de arquitectura, convenciones obligatorias y comandos de verificación para agentes de IA y colaboradores.

## Licencia

Sin licencia definida todavía.
