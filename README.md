# Go2Drive

**Abrí un `.docx` desde el Explorador y abrilo en Google Docs, sin subirlo a mano.**

Go2Drive es una aplicación residente para **Windows 10/11** que intercepta documentos ofimáticos locales, los sube a una carpeta organizada de **Google Drive** y los abre en el navegador como **Google Docs, Sheets o Slides**. Vive en la bandeja del sistema, no abre ventanas en el uso diario y no requiere permisos de administrador.

Un solo ejecutable portable, escrito en **Go + Wails v3**, con datos aislados por usuario en `%LOCALAPPDATA%\Go2Drive\`.

> **Versión 0.1.0** — primer release.

---

## Índice

- [Qué es y qué problema resuelve](#qué-es-y-qué-problema-resuelve)
- [Cómo funciona](#cómo-funciona)
- [Características](#características)
- [Arquitectura y decisiones técnicas](#arquitectura-y-decisiones-técnicas)
- [Requisitos](#requisitos)
- [Importar y preparar el proyecto en local](#importar-y-preparar-el-proyecto-en-local)
- [Configurar Google Cloud y las credenciales OAuth](#configurar-google-cloud-y-las-credenciales-oauth)
- [Comandos de build](#comandos-de-build)
- [Tutorial de uso completo](#tutorial-de-uso-completo)
- [Referencia de `config.json`](#referencia-de-configjson)
- [Datos y archivos locales](#datos-y-archivos-locales)
- [Desarrollo, tests y convenciones](#desarrollo-tests-y-convenciones)
- [Solución de problemas](#solución-de-problemas)
- [Estado, limitaciones y roadmap](#estado-limitaciones-y-roadmap)
- [Documentación y licencia](#documentación-y-licencia)

---

## Qué es y qué problema resuelve

El flujo normal de trabajo con documentos de Office en la nube es tedioso: descargás un adjunto, lo abrís en Word, lo editás, lo guardás en una carpeta sincronizada o lo volvés a subir a Drive. Go2Drive elimina esos pasos intermedios:

1. Abrís el documento local como siempre (doble clic, clic derecho, "Enviar a").
2. Go2Drive lo sube a Drive en segundo plano.
3. El documento se abre directamente en el navegador, en Google Docs/Sheets/Slides (o en su formato original si así lo elegís).
4. Si volvés a abrir el mismo archivo sin cambios, se abre la copia que ya está en Drive sin volver a subirlo.

Está pensado para:

- Personas que trabajan con adjuntos de correo, Teams o WhatsApp y quieren pasar a Google Workspace sin pasos manuales.
- Equipos con Google Workspace que necesitan centralizar documentos locales en Drive.
- Usuarios que quieren un "modo archivo único": siempre el mismo documento en Drive, reemplazando al anterior.

### En 30 segundos

```powershell
# 0. Creá .env con GO2DRIVE_CLIENT_ID y GO2DRIVE_CLIENT_SECRET
#    (ver "Configurar Google Cloud y las credenciales OAuth")

# 1. Compilar con las credenciales OAuth embebidas
wails3 task build

# 2. Arrancar el daemon (la primera vez abre el navegador para vincular la cuenta)
.\bin\go2drive.exe

# 3. Abrir un documento: clic derecho → "Abrir con Go2Drive"
#    o arrastrarlo a "Enviar a" → "Abrir con Go2Drive"
#    o ejecutar:
.\bin\go2drive.exe "C:\Users\yo\Documentos\informe.docx"
```

---

## Cómo funciona

### Un solo binario, tres roles

El mismo `go2drive.exe` decide qué hacer según `os.Args`, **antes** de inicializar Wails, WebView2 o SQLite. Eso es lo que permite que el disparador viva apenas unos milisegundos.

| Rol | Invocación | Qué hace |
| --- | --- | --- |
| **Disparador CLI** | `go2drive.exe "C:\ruta\archivo.docx"` | Envía la ruta al daemon por Named Pipe y termina al recibir `ACK`. Si el daemon no está, lo arranca en segundo plano con `--minimized` y reintenta hasta 5 s. |
| **Daemon residente** | `go2drive.exe` o `go2drive.exe --minimized` | Único por sesión de Windows (mutex global). Levanta la bandeja, el Named Pipe, SQLite, OAuth y la cola de subidas. `--minimized` evita la ventana de configuración. |
| **Desinstalador** | `go2drive.exe --uninstall` | Pide al daemon que se cierre, borra toda la integración de `HKCU` y ofrece eliminar (o conservar) la carpeta de datos. |

### Recorrido de un archivo

```
Explorador / "Enviar a" / otra app
        │
        ▼
go2drive.exe "archivo.docx"          ← proceso disparador (~15 ms)
        │  JSON por \\.\pipe\Go2DrivePipe
        ▼
Daemon (bandeja del sistema)
        │
        ├─ 1. Filtra temporales (~$*, .tmp, .part, .crdownload) y 0 bytes
        ├─ 2. Abre el archivo con 3 reintentos de 300 ms
        ├─ 3. Responde ACK  ← recién acá la app de origen puede borrar el adjunto
        ├─ 4. SHA-256 + email de la cuenta
        ├─ 5. Busca en la caché local (SQLite)
        │      ├─ ya existe → abre el enlace guardado, no sube
        │      └─ no existe → sigue
        ├─ 6. Resuelve carpeta raíz y subcarpeta de fecha (singleflight)
        ├─ 7. Sube: multipart < 5 MB · resumable ≥ 5 MB
        ├─ 8. Guarda fila en history.db y actualiza "Últimos archivos"
        └─ 9. Abre el navegador con ?authuser=<email>
               + copia el enlace / manda el original a la Papelera (opcional)
```

### Modo archivo único

Cuando `single_file_mode` está activo, el flujo cambia por completo:

- Se omite SHA-256, la caché y todo el historial.
- El destino es siempre `<carpeta raíz>/<subcarpeta configurada>` (por defecto `Archivo actual`).
- Antes de subir se listan los archivos de esa subcarpeta; después de crear el nuevo, los anteriores se envían a la **papelera de Google Drive** (no se borran para siempre).
- No se aplican subcarpetas por fecha ni la política de sobrescritura.
- Solo se permite una subida a la vez: si abrís otro archivo mientras hay una en curso, se descarta con un aviso.

---

## Características

- **Un único `.exe` portable.** Sin instalador obligatorio, sin UAC, sin `HKEY_LOCAL_MACHINE`. Todo vive en `HKCU` y `%LOCALAPPDATA%\Go2Drive\`.
- **Arranque rápido.** Los argumentos CLI se evalúan antes de Wails/WebView2/SQLite; el disparador no crea ventanas ni base de datos.
- **Instancia única.** Mutex global `Global\Go2DriveSingleInstanceMutex`; si ya hay un daemon, la segunda instancia le pide mostrar la configuración y sale.
- **IPC por Named Pipe** (`\\.\pipe\Go2DrivePipe`) con JSON, respuestas `ACK`/`ERR`, timeouts y autoarranque del daemon.
- **Sin subidas duplicadas.** Caché por `(SHA-256, nombre de archivo, cuenta)` en SQLite. Renombrar un archivo cuenta como archivo nuevo.
- **Carpetas por fecha opcionales:** `YYYY-MM-DD` (diaria), `YYYY-Www` (semanal), `YYYY-MM` (mensual), protegidas con `singleflight` para no duplicar carpetas en subidas concurrentes.
- **Conversión opcional** a Google Docs/Sheets/Slides, con *fallback* automático al formato original si Drive rechaza la conversión por límites.
- **Resiliencia:** filtros de temporales, reintentos ante archivos bloqueados, detección de `invalid_grant`, chequeo TCP de conectividad (1,5 s), cola FIFO con 3 workers y archivos retenidos durante el login OAuth.
- **Post-acciones configurables:** abrir en el navegador/perfil elegido, copiar el enlace limpio al portapapeles, mover el original a la Papelera de Windows.
- **Modo archivo único** con limpieza automática de la versión anterior en Drive.
- **Bandeja nativa de Wails v3:** abrir configuración, últimos 5 archivos, pausar interceptación, salir. Ventana de configuración creada de forma diferida (bajo consumo en reposo).
- **Notificaciones toast nativas** con acciones: "Copiar enlace" al terminar y "Reintentar" cuando falla una subida.
- **Integración real con Windows:** inicio automático, menú contextual, "Enviar a", `RegisteredApplications`, ProgIDs, `AUMID` y página de "Aplicaciones predeterminadas".
- **Desinstalación limpia** desde la UI o por CLI, incluyendo la eliminación opcional de datos locales.

---

## Arquitectura y decisiones técnicas

### Estructura del repositorio

```
go2drive/
├── main.go                         # Entrada: CLI temprano → mutex → logger → SQLite → Wails → tray → pipe
├── Taskfile.yml                    # Pipeline oficial (delega a build/<OS>/Taskfile.yml)
├── build/                          # Assets de empaquetado, iconos, manifiesto, config de Wails
│   ├── config.yml                  # Metadatos de producto usados por el empaquetado
│   ├── windows/                    # icon.ico, wails.exe.manifest, info.json, NSIS, MSIX
│   ├── icon-work/                  # Scripts que generan los .ico desde SVG
│   └── filetype-icons/             # SVG de los iconos por familia (Word/Excel/PowerPoint/genérico)
├── frontend/
│   ├── index.html                  # Ventana de configuración (4 pestañas)
│   ├── src/main.ts                 # Lógica de la UI contra los bindings
│   ├── src/style.css               # Estilos (claro/oscuro, variables CSS)
│   ├── bindings/                   # Generado por `wails3 generate bindings`
│   └── dist/                       # Build de Vite; se embebe con //go:embed (gitignored)
└── internal/
    ├── auth/                       # OAuth2 loopback, token.json, refresh, invalid_grant, página de callback
    ├── browser/                    # Apertura de URLs, escaneo de perfiles Chromium, ?authuser=
    ├── cli/                        # Parseo de os.Args: archivo, --minimized, --uninstall
    ├── config/                     # config.json atómico, rutas, logger rotativo
    ├── db/                         # SQLite (modernc.org/sqlite), migraciones y consultas
    ├── drive/                      # SHA-256, carpetas, singleflight, subida, conversión y fallback
    ├── fileicons/                  # Iconos .ico por familia embebidos en el binario
    ├── ipc/                        # Servidor/cliente Named Pipe, ACK/ERR
    ├── notify/                     # Toasts de Windows con acciones (AUMID Go2Drive.App)
    ├── processor/                  # Cola FIFO, worker pool (3), filtros, reintentos y post-acciones
    ├── tray/                       # System Tray nativo y ventana de configuración diferida
    ├── ui/                         # Servicio Go expuesto al frontend + integración con Windows
    └── win32/                      # Mutex, registro HKCU, SendTo, Papelera, AUMID, diálogos, uninstall
```

### Stack y por qué se eligió cada pieza

| Tecnología | Dónde se usa | Por qué |
| --- | --- | --- |
| **Go 1.26+** | Todo el backend | Binario estático, arranque en milisegundos, concurrencia simple (`goroutine` + `channel`) y sin runtime que instalar. Ideal para un daemon residente y un disparador que debe vivir ~15 ms. |
| **Wails v3** | Ventana de configuración, System Tray, menús, notificaciones | Usa el **WebView2 nativo** de Windows en lugar de empaquetar Chromium: el `.exe` pesa ~25 MB en vez de ~150 MB. v3 aporta tray nativo, menús dinámicos, servicios y bindings tipados. |
| **Vite + TypeScript vanilla** | `frontend/` | Sin framework de UI: la ventana es un formulario simple. Vite da HMR en desarrollo y un bundle mínimo en producción; TypeScript valida los modelos generados. |
| **Wails bindings** | `frontend/bindings/` | El frontend llama métodos Go tipados (`UI.GetConfig()`, `UI.SaveConfig()`, etc.) sin escribir HTTP a mano. Se regeneran con `wails3 generate bindings`. |
| **`modernc.org/sqlite`** | `internal/db` | SQLite puro en Go, **sin CGO**. Permite `CGO_ENABLED=0` y compilación cruzada sin GCC. |
| **`github.com/Microsoft/go-winio`** | `internal/ipc` | Named Pipes idiomáticos sobre `net.Conn`, con `DialPipe` y timeouts. Evita syscalls manuales y funciona bien con `bufio`. |
| **`golang.org/x/sys/windows`** | `internal/win32` | Registro (`HKCU`), mutex global, `ShellExecuteW`, `SHFileOperationW` y diálogos nativos sin CGO. |
| **`golang.org/x/sync/singleflight`** | `internal/drive` | Drive permite carpetas con el mismo nombre. `singleflight` garantiza que N subidas concurrentes resuelvan/crean **una sola** carpeta por clave `cuenta + ruta`. |
| **`google.golang.org/api/drive/v3` + `golang.org/x/oauth2`** | `internal/auth`, `internal/drive` | SDK oficial de Drive y OAuth2, con refresh automático y soporte de subida multipart/resumable. |
| **`log/slog` + writer rotativo propio** | `internal/config` | Log estructurado, sin dependencias, con rotación de 5 MB y 2 respaldos. |
| **Servicio de notificaciones de Wails v3** | `internal/notify` | Toasts nativos con botones, usando el `AUMID` de la app para que Windows muestre "Go2Drive" y su icono. |
| **`//go:embed`** | `main.go`, `internal/fileicons` | El frontend compilado y los iconos viajan dentro del `.exe`: no hay archivos externos que se puedan perder. |
| **PowerShell (solo para `.lnk`)** | `internal/win32` | Crear el acceso de "Enviar a" requiere `WScript.Shell` (COM). Se invoca oculto y una sola vez, sin agregar dependencias al binario. |

### Principios de diseño

- **`main.go` no tiene lógica de negocio.** Solo orquesta: parsea CLI, adquiere el mutex, carga configuración, construye dependencias y arranca Wails.
- **Los paquetes de `internal/` son independientes y testeables.** `drive` no sabe de Wails; `processor` no sabe de la UI.
- **La UI nunca bloquea al daemon.** La ventana se crea solo cuando se pide y cerrarla la oculta (`WindowClosing` + `Hide` + `e.Cancel()`); WebView2 sigue vivo pero sin ventana.
- **Nada escribe fuera de `HKCU` ni de `%LOCALAPPDATA%`.** Sin UAC, sin `Program Files`, sin claves globales de máquina.
- **CGO deshabilitado.** Todo el stack compila de forma pura (`CGO_ENABLED=0`).
- **Escritura atómica.** `config.json` y `token.json` se escriben a `.tmp`, se hace `Sync()` y se renombran con `os.Rename`.
- **Errores con contexto.** Red, archivos, registro y SQLite se loguean en `app.log`; no se descartan con `_`.

### Ciclo de arranque del daemon

1. `cli.HandleEarlyExit(os.Args[1:])`. Si es un archivo o `--uninstall`, el proceso termina sin tocar Wails.
2. Se adquiere el mutex global. Si ya existe un daemon, se le envía `CMD_SHOW_CONFIG` y se sale.
3. Se crea `%LOCALAPPDATA%\Go2Drive\` y se redirige el *crash output* a `crash.log`.
4. Se abre `app.log` (rotativo) y se carga `config.json` (se crea con defaults si no existe).
5. Se escribe `app.ico` en la carpeta de datos y se sincroniza la integración de Windows (`Run`, menú contextual, SendTo, ProgIDs, AUMID).
6. Se abre SQLite en WAL y se inicializan `auth.Manager` y `drive.Client`.
7. Se declara el servicio `ui.Service` y se crea la app de Wails con los servicios de UI y notificaciones.
8. Se construyen el notifier, el tray, la ventana diferida, la cola de procesamiento, el Named Pipe y sus handlers.
9. Si no hay sesión y no se arrancó con `--minimized`, se lanza el OAuth loopback.
10. `app.Run()` queda bloqueado hasta que el usuario elija **Salir** o se reciba `CMD_QUIT`.

### Modelo de concurrencia y resiliencia

- **Cola FIFO en memoria** de 256 elementos con **3 workers**. Si se llena, el archivo se descarta con notificación.
- **Un slot exclusivo** en modo archivo único: una sola subida a la vez, incluso con 3 workers.
- **Handles retenidos durante el login:** si no hay sesión, el archivo se mantiene abierto y se encola; al completar el OAuth se procesa solo (`DrainOnboardingFiles`).
- **`invalid_grant`:** se borra `token.json`, se notifica, se relanza el login y el archivo se reencola.
- **Sin conectividad:** chequeo TCP a `www.googleapis.com:443` (1,5 s) antes de llamar a la API; el toast de error ofrece reintentar.
- **Panic isolation:** cada job corre dentro de un `recover()` para que un fallo en una notificación o en el tray no tumbe el daemon.

### Persistencia

SQLite en modo WAL con `SetMaxOpenConns(1)` y `busy_timeout=5000` para serializar escrituras:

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

CREATE INDEX IF NOT EXISTS idx_hash_account
    ON uploaded_files(sha256, account_email);
CREATE INDEX IF NOT EXISTS idx_name_folder_account
    ON uploaded_files(file_name, target_folder_id, account_email);
CREATE INDEX IF NOT EXISTS idx_uploaded_at
    ON uploaded_files(uploaded_at DESC);
```

La migración a la versión 1 reconstruye tablas viejas cuya clave única no incluía `file_name` (renombrar un archivo debe tratarse como subida nueva).

### Integración con Windows (`HKEY_CURRENT_USER`)

| Funcionalidad | Implementación |
| --- | --- |
| **Inicio automático** | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` → `Go2Drive = "<exe>" --minimized` |
| **Menú contextual** | `HKCU\Software\Classes\SystemFileAssociations\.ext\shell\OpenInGo2Drive` → `"<exe>" "%1"`, con icono por familia |
| **"Enviar a"** | Acceso directo `%APPDATA%\Microsoft\Windows\SendTo\Abrir con Go2Drive.lnk` |
| **Programa predeterminado** | `HKCU\Software\RegisteredApplications` + `HKCU\Software\Go2Drive\Capabilities\FileAssociations` + un ProgID por familia + `Applications\<exe>` + `App Paths` + `OpenWithProgids/List` |
| **Aplicaciones predeterminadas** | La app **no** puede modificar `UserChoice` (Windows lo bloquea). El botón abre `ms-settings:defaultapps?registeredAppUser=Go2Drive` para que el usuario confirme. |
| **Toasts** | `HKCU\Software\Classes\AppUserModelId\Go2Drive.App` con `DisplayName` e `IconUri` |
| **Papelera** | `SHFileOperationW` con `FOF_ALLOWUNDO` y `FOF_NOCONFIRMATION` |

### Protocolo del Named Pipe

| Elemento | Valor |
| --- | --- |
| Endpoint | `\\.\pipe\Go2DrivePipe` |
| Mensaje de archivo | `{"type":"open_file","path":"C:\\...\\doc.docx"}` |
| Comando | `{"type":"command","command":"CMD_SHOW_CONFIG"}` / `CMD_QUIT` |
| Respuesta OK | `{"status":"ACK"}` |
| Respuesta de error | `{"status":"ERR","error":"..."}` |
| Timeouts | Dial 200 ms · abrir archivo 15 s · comando 3 s · espera de arranque 5 s |
| Reintento | Cada 100 ms hasta 5 s después de lanzar `--minimized` |

### Seguridad

- **Scope mínimo:** `https://www.googleapis.com/auth/drive.file`. Go2Drive solo accede a los archivos y carpetas que él mismo crea o abre.
- **Token por usuario:** `token.json` se renueva automáticamente y se escribe de forma atómica. `invalid_grant` lo elimina y relanza el login.
- **Credenciales de app:** `client_id` / `client_secret` se embeben al compilar (`-X`). En una *Desktop app* de Google el secreto no es confidencial (viaja en el binario), pero el scope restringido limita el impacto. Se pueden sobreescribir por máquina en `config.json`.
- **Sin telemetría ni servidores propios.** La app habla únicamente con las APIs de Google.
- **Sin elevación.** Nunca se escribe en `HKEY_LOCAL_MACHINE` ni en `C:\Program Files`.

---

## Requisitos

### Para usar el binario ya compilado

- **Windows 10/11 x64** (también puede compilarse para ARM64).
- **WebView2 Runtime** (viene con Windows 11 y con la mayoría de Windows 10; si falta, se instala desde Microsoft).
- Conexión a internet y una cuenta de Google.
- **Nada más.** No hace falta Go, Node ni permisos de administrador.

### Para desarrollar y compilar

| Herramienta | Versión | Verificación |
| --- | --- | --- |
| **Go** | 1.26 o superior (lo exige `go.mod`) | `go version` |
| **Wails v3 CLI** | 3.1.x | `wails3 version` |
| **Node.js + npm** | Node 20.19+ o 22.12+ (Vite 8) | `node --version` · `npm --version` |
| **WebView2** | Cualquier versión reciente | `wails3 doctor` |
| **makensis** | Opcional, solo para instalador NSIS | `makensis -VERSION` |
| **Docker** | Opcional, solo para builds CGO en otros SO | `docker info` |

Instalación de la CLI de Wails (conviene que coincida con la librería de `go.mod`, hoy `v3.1.0`):

```powershell
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
```

Si preferís la última versión publicada: `go install github.com/wailsapp/wails/v3/cmd/wails3@latest`.

Asegurate de que `%USERPROFILE%\go\bin` esté en el `PATH`. Verificá el entorno con:

```powershell
wails3 doctor
```

### Versiones exactas del proyecto

Estas son las versiones que quedan fijadas por el repositorio. Las dependencias transitivas de Go están bloqueadas en `go.sum` y las del frontend en `package-lock.json`.

| Componente | Versión | Dónde se fija |
| --- | --- | --- |
| **Go2Drive** (aplicación) | `0.1.0` | `internal/version/version.go`, `build/config.yml`, `frontend/package.json` |
| **Go** (directiva del módulo) | `1.26.0` | `go.mod` |
| **Wails v3** (librería) | `v3.1.0` | `go.mod` |
| **Wails CLI** (`wails3`) | `v3.1.0` recomendada | Instalación con `go install ...@v3.1.0` |
| **`@wailsio/runtime`** | `3.1.0` | `frontend/package.json` |
| **Vite** | `8.4.0` (rango `^8.2.4`) | `frontend/package-lock.json` |
| **TypeScript** | `4.9.5` (rango `^4.9.3`) | `frontend/package-lock.json` |
| **go-winio** | `v0.6.4` | `go.mod` |
| **golang.org/x/oauth2** | `v0.38.0` | `go.mod` |
| **golang.org/x/sync** (`singleflight`) | `v0.25.0` | `go.mod` |
| **golang.org/x/sys** | `v0.50.0` | `go.mod` |
| **google.golang.org/api** (Drive v3) | `v0.317.0` | `go.mod` |
| **modernc.org/sqlite** | `v1.63.0` | `go.mod` |
| **go-toast/v2** (toasts, indirecta) | `v2.0.3` | `go.mod` |

### Entorno con el que se validó esta documentación

No es un requisito exacto: es el entorno usado para compilar y probar el proyecto mientras se escribió este README. Las dependencias reales quedan bloqueadas por `go.sum` y `package-lock.json`.

| Herramienta | Versión verificada |
| --- | --- |
| **Go** | `go1.27.4 windows/amd64` |
| **Wails CLI** | `v3.1.0` |
| **Node.js** | `v26.13.0` |
| **npm** | `11.20.0` |
| **Windows** | Windows 11 (NT `10.0.26300`) |
| **WebView2 Runtime** | `158.0.4370.45` |
| **makensis** | No instalado (opcional, solo para NSIS) |

Para consultar las versiones en tu máquina o en un binario ya compilado:

```powershell
go version
wails3 version
node --version
npm --version

go list -m all                       # todas las dependencias Go
go version -m .\bin\go2drive.exe     # módulos realmente embebidos en el .exe
npm ls --depth=0 --prefix frontend   # dependencias directas del frontend
```

Para reproducir el frontend exactamente con las versiones del lockfile, usá `npm ci` en lugar de `npm install`.

> **Versión de la aplicación:** `0.1.0` (primer release). Está unificada en `internal/version/version.go`, `build/config.yml`, `frontend/package.json`, `build/windows/info.json`, el manifiesto de Windows y los metadatos de MSIX/NSIS. Al compilar con `go build` local, `go version -m` sigue mostrando el módulo como `(devel)`; la versión real se registra en `app.log` al arrancar el daemon. Los campos `companyName`, `productName` y `productIdentifier` de `build/config.yml` siguen siendo de plantilla hasta definir la identidad de publicación.

---

## Importar y preparar el proyecto en local

### 1. Clonar el repositorio

```powershell
git clone <URL-DEL-REPOSITORIO> go2drive
cd go2drive
```

### 2. Descargar dependencias

```powershell
# Backend
go mod download

# Frontend
cd frontend
npm install     # o `npm ci` para respetar exactamente package-lock.json
cd ..
```

> `wails3 task build` también instala las dependencias del frontend y ejecuta `go mod tidy` por vos. Los pasos manuales sirven para que el IDE resuelva todo antes de abrir el proyecto.

### 3. Abrir en el IDE

El proyecto se abre como una carpeta normal. Recomendado:

- **VS Code / Cursor** con las extensiones **Go** y **ESLint/Prettier** (opcional).
- **GoLand**: abrir la raíz; detecta `go.mod` automáticamente.
- Configurar el formateo de Go (`gofmt`) y TypeScript.

Para que el IDE vea los bindings del frontend:

```powershell
wails3 generate bindings
```

Esto regenera `frontend/bindings/` a partir de los métodos Go expuestos. **Cada vez que agregues o cambies un método público de `internal/ui/service.go` (o de otro servicio registrado), volvé a ejecutarlo.**

### 4. Verificar que todo compila

```powershell
go vet ./...
go test ./...
```

Si querés compilar sin Wails (verificación rápida del backend), primero generá el frontend:

```powershell
cd frontend
npm run build
cd ..

$env:CGO_ENABLED = "0"
$env:GOOS        = "windows"
$env:GOARCH      = "amd64"
go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
```

### 5. Primer arranque en desarrollo

```powershell
# Opción A: pipeline completo (recomendado)
wails3 task build DEV=true
.\bin\go2drive.exe

# Opción B: modo desarrollo con hot-reload del frontend
wails3 dev
```

`wails3 dev` levanta Vite, recompila el backend y abre la app; **queda en primer plano** y no termina solo. No lo uses en scripts de CI ni en tareas automatizadas.

---

## Configurar Google Cloud y las credenciales OAuth

Go2Drive necesita un **cliente OAuth de tipo "Desktop app"**. Es gratis y se configura una sola vez por organización o desarrollador.

### 1. Crear el proyecto

1. Entrá a [Google Cloud Console](https://console.cloud.google.com/).
2. Creá un proyecto nuevo (por ejemplo `Go2Drive`).

### 2. Habilitar la API

1. **APIs y servicios → Biblioteca**.
2. Buscá **Google Drive API** y pulsá **Habilitar**.

### 3. Configurar la pantalla de consentimiento

1. **APIs y servicios → Pantalla de consentimiento OAuth** (en la consola nueva aparece como **Google Auth Platform**).
2. Elegí el tipo:
   - **Interno**: solo cuentas de tu organización de Google Workspace. No requiere verificación.
   - **Externo**: cualquier cuenta de Google. Mientras esté en **Testing**, solo pueden entrar los usuarios de prueba que agregues (máximo 100).
3. Completá nombre de la app, correo de soporte y datos del desarrollador.
4. En **Permisos**, agregá `https://www.googleapis.com/auth/drive.file`.
5. Si usás **Externo**, agregá a tus usuarios de prueba o publicá la app en **Producción**.

### 4. Crear las credenciales

1. **APIs y servicios → Credenciales → Crear credenciales → ID de cliente OAuth**.
2. Tipo de aplicación: **Aplicación de escritorio (Desktop app)**.
3. Copiá el **Client ID** y el **Client secret**.

> El flujo usa *loopback* (`http://127.0.0.1:<puerto>/callback`). Las Desktop apps no necesitan registrar esa URL manualmente.

### 5. Poner las credenciales en el proyecto

Creá un archivo `.env` en la raíz (ya está en `.gitignore`):

```ini
GO2DRIVE_CLIENT_ID=1234567890-abcdef.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxxxxxxxxxxxxxx
```

`wails3 task build` lee ese archivo automáticamente y las embebe en el `.exe` con `-ldflags -X`.

Alternativas:

- Exportarlas en la sesión de PowerShell antes de compilar (ver [Comandos de build](#comandos-de-build)).
- Pasarlas a mano con `-X go2drive/internal/auth.defaultClientID=...` y `...defaultClientSecret=...`.
- Dejarlas vacías en el binario y cargar `custom_client_id` / `custom_client_secret` en `%LOCALAPPDATA%\Go2Drive\config.json` (solo esa máquina).

> **Importante:** si compilás sin credenciales, el login falla con `Error 401: invalid_client`. La app lo detecta antes de abrir el navegador y devuelve un error claro (`ErrMissingCredentials`). También recibís `Error 403: access_denied` si tu cuenta no es usuario de prueba y la app sigue en modo Testing.

---

## Comandos de build

Todos los comandos se ejecutan desde la raíz del repositorio.

### Build de producción (recomendado para distribuir)

> El proyecto es **Windows-only**: el binario resultante solo corre en Windows. Como no usa CGO, también se puede compilar desde Linux/macOS con `CGO_ENABLED=0` y `GOOS=windows` (o con el contenedor de `wails3 task setup:docker`).

```powershell
$env:GO2DRIVE_CLIENT_ID     = "1234567890-abcdef.apps.googleusercontent.com"
$env:GO2DRIVE_CLIENT_SECRET = "GOCSPX-xxxxxxxxxxxxxxxx"
wails3 task build
```

O simplemente creá `.env` y ejecutá:

```powershell
wails3 task build
```

Resultado: **`bin\go2drive.exe`** (~25 MB), con el frontend, los iconos y las credenciales embebidas.

Qué hace el pipeline (`Taskfile.yml` → `build/windows/Taskfile.yml`):

1. `go mod tidy`.
2. Instala dependencias del frontend y ejecuta `wails3 generate bindings -clean`.
3. Compila el frontend con Vite (`frontend/dist/`).
4. Genera los iconos de la app (`.ico` multitamaño para DPI) y los iconos por tipo de archivo.
5. Genera el `.syso` de Windows con icono y manifiesto `asInvoker`.
6. Compila con:
   `-tags production -trimpath -buildvcs=false -ldflags="-w -s -H windowsgui <credenciales>"`.
7. Avisa si el binario quedó **sin** credenciales OAuth.

### Build de desarrollo

```powershell
wails3 task build DEV=true
```

Sin `-tags production`, sin `-w -s` y con `-gcflags=all="-l"` para facilitar el debug. El binario sigue siendo `bin\go2drive.exe`.

### Otras variantes

```powershell
# Arquitectura ARM64
wails3 task build ARCH=arm64

# Ofuscado con garble (requiere garble instalado)
wails3 task build OBFUSCATED=true

# Ejecutar el binario compilado
wails3 task run

# Limpiar y reconstruir desde cero
Remove-Item -Recurse -Force bin, frontend\dist, .task -ErrorAction SilentlyContinue
wails3 task build
```

### Compilación directa con Go

Útil para verificar que el backend compila sin CGO. **Requiere que `frontend/dist/` exista** porque se embebe con `//go:embed all:frontend/dist`.

```powershell
cd frontend
npm install
npm run build
cd ..

$env:CGO_ENABLED = "0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
```

Con credenciales embebidas:

```powershell
go build -ldflags "-H windowsgui -X go2drive/internal/auth.defaultClientID=TU_CLIENT_ID -X go2drive/internal/auth.defaultClientSecret=TU_CLIENT_SECRET" -o bin/go2drive.exe .
```

> Un build con `-H windowsgui` a secas **no** sirve para repartir: queda con `REPLACE_WITH_CLIENT_ID` y el login devuelve `401 invalid_client`.

### Instalador NSIS (opcional)

Requiere [NSIS](https://nsis.sourceforge.io/) (`makensis` en el `PATH`).

```powershell
# Instalador por usuario (sin UAC, coherente con la filosofía de la app)
wails3 task windows:package INSTALL_SCOPE=user

# Instalador para toda la máquina (requiere admin)
wails3 task windows:package INSTALL_SCOPE=machine
```

El instalador queda en **`bin\go2drive-<arch>-installer.exe`** (por ejemplo `bin\go2drive-amd64-installer.exe`). La versión ya está unificada en `0.1.0`; antes de publicarlo, revisá `companyName`, `productName` y `productIdentifier` en `build\config.yml`, que todavía tienen valores de plantilla (`My Company`, `My Product`) y se usan como nombre de producto y carpeta de instalación.

### Paquete MSIX (opcional)

```powershell
wails3 task install:msix:tools
wails3 task windows:package FORMAT=msix
```

### Firmar el binario o el instalador (opcional)

```powershell
wails3 setup signing
wails3 task windows:sign
wails3 task windows:sign:installer
```

### Verificación antes de dar un cambio por terminado

```powershell
wails3 generate bindings   # si cambiaste métodos expuestos al frontend
go vet ./...
go test ./...

$env:CGO_ENABLED = "0"
$env:GOOS        = "windows"
$env:GOARCH      = "amd64"
go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
```

---

## Tutorial de uso completo

### 1. Primer arranque

1. Ejecutá `bin\go2drive.exe` (doble clic o desde PowerShell).
2. Si es la primera vez, la app:
   - Crea `%LOCALAPPDATA%\Go2Drive\` con `config.json`, `app.log`, `app.ico` y la base SQLite.
   - Registra la integración con Windows (inicio automático, menú contextual, "Enviar a", AUMID y ProgIDs).
   - Abre el navegador para vincular tu cuenta de Google.
3. Autorizá el acceso con el scope `drive.file`. Al terminar, la pestaña muestra **"Go2Drive vinculado correctamente"** y podés cerrarla.
4. Aparece el icono de Go2Drive en la bandeja del sistema (junto al reloj).
5. El daemon queda corriendo. Cerrar la ventana de configuración **no** lo cierra: solo la oculta.

> Si arrancás con `--minimized` (por ejemplo, desde el inicio automático) y no hay sesión, el login no se abre solo. Abrí la configuración desde el tray y pulsá **Vincular cuenta**.

### 2. Formas de abrir un documento

Hay varias formas de dispararlo, todas terminan en el mismo flujo:

| Camino | Cómo |
| --- | --- |
| **Menú contextual** | Clic derecho en el archivo → **Abrir con Go2Drive**. Disponible para las extensiones habilitadas. |
| **"Enviar a"** | Clic derecho → **Enviar a** → **Abrir con Go2Drive**. |
| **Línea de comandos** | `.\bin\go2drive.exe "C:\ruta\documento.docx"` |
| **Programa predeterminado** | Doble clic (requiere confirmar la asociación en Configuración de Windows). |

Al abrirlo:

- Se muestra el toast **"Subiendo archivo..."**.
- Al terminar, el navegador abre el documento con el perfil elegido.
- Aparece el toast **"Listo: nombre.docx"** con el botón **Copiar enlace**.
- El archivo queda listado en **Últimos archivos** del tray (excepto en modo archivo único, que no usa historial).

Si el archivo ya estaba subido sin cambios, se abre directo desde Drive (sin consumir ancho de banda de subida).

### 3. La bandeja del sistema

| Ítem | Acción |
| --- | --- |
| **Clic izquierdo / doble clic** | Abre (o enfoca) la ventana de configuración. |
| **Abrir configuración** | Lo mismo, desde el menú. |
| **Últimos archivos** | Submenú con los 5 documentos más recientes. Al hacer clic se abre su enlace en Drive. |
| **Pausar interceptación** | Suspende temporalmente el procesamiento. El tooltip del icono muestra "Go2Drive (Pausado)". Los archivos que lleguen se ignoran hasta reanudar (el estado no se conserva al reiniciar la app). |
| **Salir** | Cierra ordenadamente el Named Pipe, la cola, SQLite y el proceso. |

### 4. Ventana de configuración

La ventana tiene cuatro pestañas. **Los cambios se guardan solos** ~300 ms después de la última modificación; el indicador de la barra lateral muestra "Guardando…" / "Guardado".

#### Pestaña **Cuenta**

| Elemento | Qué hace |
| --- | --- |
| **Estado** | Punto verde + email si hay sesión; "Sin vincular" si no. |
| **Vincular cuenta / Cambiar cuenta** | Inicia el OAuth loopback. Si ya había una cuenta, primero revoca el token anterior para que puedas elegir otra. |
| **Cerrar sesión** | Revoca el token en Google y elimina `token.json`. Los archivos ya subidos en Drive no se tocan. |
| **Pausar interceptación** | Equivale al check del tray. Útil para trabajar sin que se abran documentos. |

#### Pestaña **Destino en Drive**

| Elemento | Qué hace |
| --- | --- |
| **Nombre de la carpeta raíz** | Carpeta que Go2Drive crea (o reutiliza) en tu Drive. Por defecto `Go2Drive`. Si cambiás el nombre, se vuelve a resolver la carpeta en la próxima subida. |
| **Organizar en subcarpetas por fecha** | Agrupa los archivos dentro de la carpeta raíz. |
| **Frecuencia** | **Diaria** → `2026-11-27` · **Semanal** → `2026-W48` · **Mensual** → `2026-11`. |

Ejemplo con frecuencia mensual:

```
Mi unidad/
└── Go2Drive/
    ├── 2026-10/
    │   └── presupuesto.xlsx
    └── 2026-11/
        └── informe.docx
```

#### Pestaña **Comportamiento y formatos**

| Opción | Default | Qué hace |
| --- | --- | --- |
| **Mantener un solo archivo en Drive** | Off | Activa el modo archivo único: destino fijo `<raíz>/<subcarpeta>`, sin historial ni deduplicación, y el archivo anterior se envía a la papelera de Drive. |
| **Nombre de la subcarpeta** | `Archivo actual` | Solo se usa en modo archivo único. Las barras `/` y `\` se reemplazan por `-` y se limita a 120 caracteres. |
| **Mantener formato original** | ✅ | Sube el `.docx`, `.xlsx`, `.pptx` tal cual. Se abre con el visor de Drive. |
| **Convertir siempre a formato Google** | | Convierte a Docs/Sheets/Slides nativos. |
| **Convertir automáticamente formatos antiguos** | ✅ | Convierte `.doc`, `.xls` y `.ppt` aunque la opción anterior esté desactivada. |
| **Al reabrir un archivo modificado → Crear copia nueva** | ✅ | Conserva la versión anterior y sube una copia con el mismo nombre. |
| **Al reabrir un archivo modificado → Sobrescribir archivo en Drive** | | Actualiza el contenido del archivo existente y mantiene el mismo enlace. |
| **Copiar enlace al portapapeles** | Off | Copia la URL limpia de Drive después de subir/abrir. |
| **Mover archivo local a la Papelera** | Off | Envía el original a la Papelera de Windows después de subirlo (recuperable). |

> La conversión puede fallar si el documento supera los límites de Google (tamaño, celdas, complejidad). En ese caso Go2Drive **reintenta automáticamente sin convertir** y avisa en el log/toast.

#### Pestaña **Sistema, extensiones y navegador**

| Elemento | Qué hace |
| --- | --- |
| **Navegador y perfil** | Lista Chrome, Edge y Brave detectados, con sus perfiles leídos de `Local State`. También incluye **Predeterminado del sistema**. El perfil elegido recibe `--profile-directory=...`, así el documento se abre con la cuenta correcta. |
| **Iniciar con Windows** | Crea/elimina el valor `Run` de `HKCU` con `--minimized`. |
| **Menú contextual (clic derecho)** | Registra/elimina "Abrir con Go2Drive" para cada extensión habilitada. |
| **Agregar a "Enviar a"** | Crea/elimina el acceso directo en `%APPDATA%\Microsoft\Windows\SendTo`. |
| **Configurar como programa predeterminado** | Abre `Configuración → Aplicaciones → Aplicaciones predeterminadas` filtrada a Go2Drive. Windows exige que el usuario confirme. |
| **Extensiones habilitadas** | 11 casillas: `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`, `.csv`, `.ods`, `.odt`, `.odp`, `.rtf`. Por defecto vienen activas las 6 de Office. |
| **Limpiar historial local** | Borra `uploaded_files` de SQLite y vacía "Últimos archivos". **No** borra nada de Drive. |
| **Abrir carpeta de datos y logs** | Abre `%LOCALAPPDATA%\Go2Drive\` en el Explorador. |
| **Restablecer y eliminar integración con Windows** | Borra inicio automático, menú contextual, "Enviar a", AUMID, ProgIDs y registro como app predeterminada. Pregunta si además querés borrar la carpeta de datos (y en ese caso cierra la app). |

### 5. Notificaciones toast

| Toast | Cuándo | Acciones |
| --- | --- | --- |
| **Subiendo archivo...** | Al comenzar a procesar un archivo (también si luego resulta ser un cache hit). | — |
| **Listo: archivo.docx** | Subida completada o cache hit. | **Copiar enlace**; clic en el cuerpo abre el documento. |
| **Sesión expirada** | Google devolvió `invalid_grant`. | Reabre el login; el archivo queda retenido. |
| **Sin conexión a internet** | Falló el chequeo TCP a Google. | **Reintentar**. |
| **Error de subida** | Archivo bloqueado, error de API, etc. | **Reintentar** cuando aplica. |
| **Modo archivo único** | Ya hay otra subida en curso. | Aviso informativo. |

Si no ves los toasts, revisá **Configuración → Sistema → Notificaciones** y el modo **No molestar / Asistente de concentración**.

### 6. Recetas útiles

**Trabajo diario, sin carpetas por fecha**

- Carpeta raíz: `Go2Drive`
- Subcarpetas por fecha: off
- Formato: mantener original (o convertir siempre, si trabajás 100 % en Google)
- Archivo modificado: sobrescribir

**Archivo histórico mensual**

- Subcarpetas por fecha: on, **Mensual**
- Archivo modificado: crear copia nueva
- Copiar enlace: opcional

**"Siempre el mismo documento" (modo pizarra)**

- Modo archivo único: on
- Subcarpeta: `Archivo actual`
- Ventaja: en Drive siempre hay un solo archivo; el anterior va a la papelera.
- Ojo: si esa subcarpeta ya tenía archivos, la primera subida también los manda a la papelera de Drive.
- Limitación: no hay historial y no podés abrir dos documentos a la vez (el segundo se descarta).

**No dejar rastro local**

- Mover archivo local a la Papelera: on
- Copiar enlace: off
- Tené en cuenta que el original se pierde de tu disco (queda recuperable en la Papelera de Windows).

### 7. Línea de comandos

```powershell
# Daemon normal (si no hay sesión, abre el login)
.\bin\go2drive.exe

# Daemon silencioso, ideal para el inicio con Windows
.\bin\go2drive.exe --minimized

# Disparador: manda un archivo al daemon y termina
.\bin\go2drive.exe "C:\Users\yo\Documentos\informe.docx"

# Desinstalar: cierra el daemon y borra la integración con Windows
.\bin\go2drive.exe --uninstall
```

| Flag | Efecto |
| --- | --- |
| *(sin flags)* | Daemon interactivo. |
| `--minimized` | Daemon sin ventana. |
| `--uninstall` | Desinstalación lógica (registro + accesos + datos opcionales). |
| `-Embedding` / `/Embedding` | Ignorado: lo usa Windows al activar la app desde un toast. |
| `"ruta"` | Modo disparador. Cualquier argumento que no empiece con `--` se interpreta como archivo. |

### 8. Desinstalar

**Desde la UI:** pestaña **Sistema** → **Restablecer y eliminar integración con Windows**. Podés elegir si borrar también `%LOCALAPPDATA%\Go2Drive`.

**Desde la CLI:**

```powershell
.\bin\go2drive.exe --uninstall
```

El desinstalador:

1. Envía `CMD_QUIT` al daemon y espera hasta 5 s a que libere el mutex.
2. Borra todas las claves de `HKCU` creadas por la app y el acceso de "Enviar a".
3. Si la carpeta de datos existe, pregunta con un diálogo si querés borrarla.
4. Si decidís conservarla, desactiva los flags de integración en `config.json` para que un arranque posterior no vuelva a crearlas.

La app **no** borra tus archivos de Google Drive. Tampoco se autodestruye: si querés eliminar también el `.exe`, borralo a mano después de desinstalar.

---

## Referencia de `config.json`

Ubicación: `%LOCALAPPDATA%\Go2Drive\config.json`. Se escribe de forma atómica y se puede editar a mano con la app cerrada.

| Clave | Tipo | Default | Descripción |
| --- | --- | --- | --- |
| `root_folder_name` | string | `"Go2Drive"` | Carpeta raíz en Drive. |
| `root_folder_id` | string | `""` | ID resuelto de la carpeta raíz. Se actualiza solo; no hace falta tocarlo. |
| `date_subfolders_enabled` | bool | `false` | Activa subcarpetas por fecha. |
| `date_subfolder_mode` | string | `"monthly"` | `daily`, `weekly` o `monthly`. |
| `convert_to_google_format` | bool | `false` | Convertir siempre a Docs/Sheets/Slides. |
| `auto_convert_legacy_formats` | bool | `true` | Convertir `.doc`, `.xls`, `.ppt` automáticamente. |
| `overwrite_modified_files` | bool | `false` | Sobrescribir en Drive al reabrir un archivo modificado. |
| `single_file_mode` | bool | `false` | Modo archivo único. |
| `single_file_folder_name` | string | `"Archivo actual"` | Subcarpeta usada por el modo archivo único. |
| `enabled_extensions` | string[] | 6 extensiones de Office | Extensiones interceptadas. Valores permitidos: los 11 de `SupportedExtensions`. |
| `browser_binary_path` | string | `""` | Ruta del navegador. Vacío = predeterminado del sistema. |
| `browser_profile_dir` | string | `""` | Perfil de Chromium (`Default`, `Profile 1`, ...). |
| `copy_link_to_clipboard` | bool | `false` | Copiar el enlace al portapapeles. |
| `trash_local_after_upload` | bool | `false` | Enviar el original a la Papelera de Windows. |
| `start_with_windows` | bool | `true` | Crear el valor `Run` de `HKCU`. |
| `context_menu_enabled` | bool | `true` | Registrar "Abrir con Go2Drive". |
| `sendto_shortcut_enabled` | bool | `true` | Crear el acceso de "Enviar a". |
| `custom_client_id` | string | `""` | Sobreescribe el `client_id` embebido. |
| `custom_client_secret` | string | `""` | Sobreescribe el `client_secret` embebido. |

Al guardar desde la UI, `SaveConfig` normaliza los valores: recorta espacios, fuerza `date_subfolder_mode` a un valor válido, pasa las extensiones a minúsculas, agrega el punto inicial y descarta las no soportadas. Si cambiás `root_folder_name`, `root_folder_id` se limpia para que se resuelva la carpeta nueva.

---

## Datos y archivos locales

Todo vive en `%LOCALAPPDATA%\Go2Drive\`:

| Archivo / carpeta | Contenido |
| --- | --- |
| `config.json` | Preferencias del usuario. |
| `history.db` (+ `-wal`, `-shm`) | Historial y caché anti-duplicados. |
| `token.json` | Token OAuth con `account_email`. **Contiene credenciales: no lo compartas.** |
| `app.log` (+ `.1`, `.2`) | Log rotativo (5 MB por archivo, 2 respaldos). |
| `crash.log` | Volcados de pánicos de runtime (el binario usa `-H windowsgui`, sin consola). |
| `app.ico` | Icono usado por el registro, los accesos y los toasts. |
| `icons\` | Iconos `.ico` por familia para las asociaciones del Explorador. |

Para hacer una copia de seguridad basta con copiar esa carpeta (con la app cerrada). Para empezar de cero, usá **Limpiar historial**; si querés reiniciar todo, cerrá la app, borrá la carpeta completa y volvé a vincular la cuenta.

---

## Desarrollo, tests y convenciones

### Tests

```powershell
go test ./...                    # todos
go test ./internal/drive/ -v     # un paquete en detalle
go test ./internal/processor/ -run TestSingleFileMode -v
```

Paquetes con tests: `auth`, `browser`, `cli`, `config`, `db`, `drive`, `fileicons`, `ipc`, `processor`, `ui`, `win32`. `notify` y `tray` dependen de APIs nativas/UI y no tienen tests unitarios.

Casos cubiertos, entre otros:

- SHA-256, nombres de subcarpetas por fecha y decisión de conversión.
- Migración y consultas del historial (incluye el cambio de clave a `sha256 + nombre + cuenta`).
- Escaneo de perfiles Chromium y construcción de URLs con `authuser`.
- Protocolo IPC (ACK, ERR, timeouts).
- Cola concurrente, filtros de temporales y modo archivo único.
- Normalización de configuración y guardado atómico.
- Mutex de instancia única.

### Convenciones

- **Go puro, sin CGO.** No agregues dependencias que requieran GCC.
- **Errores con contexto.** Nada de `_` en red, archivos o registro; logueá en `app.log`.
- **Escritura atómica** para `config.json` y `token.json`.
- **Un paquete a la vez.** Implementá y testeá en `internal/` antes de conectarlo a `main.go` o al frontend.
- **Bindings después de cambiar la API.** `wails3 generate bindings` cuando agregues métodos al servicio de UI.
- **Frontend minimalista.** HTML/CSS/TS sin frameworks; variables CSS y soporte claro/oscuro.
- **No ejecutes `wails3 dev` ni el daemon desde scripts automatizados**: no terminan solos y bloquean la sesión.

### Dónde tocar cada cosa

| Querés cambiar... | Archivo |
| --- | --- |
| Un flag de CLI | `internal/cli/cli.go` |
| Una opción nueva de configuración | `internal/config/config.go` + `internal/ui/service.go` (`normalizeConfig`) + `frontend/index.html` + `frontend/src/main.ts` |
| El flujo de subida | `internal/drive/drive.go` |
| La cola o las post-acciones | `internal/processor/processor.go` + `main.go` (`PostAction`) |
| El menú del tray o la ventana | `internal/tray/tray.go` |
| Registro de Windows, SendTo o Papelera | `internal/win32/` |
| La lógica de la UI | `frontend/src/main.ts` + `frontend/index.html` |
| El pipeline de build | `Taskfile.yml`, `build/Taskfile.yml`, `build/windows/Taskfile.yml` |
| Iconos de la app o por tipo de archivo | `build/appicon.png`, `build/filetype-icons/*.svg`, `build/icon-work/` |

---

## Solución de problemas

| Síntoma | Causa probable / solución |
| --- | --- |
| **`Error 401: invalid_client` al vincular** | El binario se compiló sin credenciales. Definí `GO2DRIVE_CLIENT_ID` / `GO2DRIVE_CLIENT_SECRET` y recompilá, o cargá `custom_client_id` / `custom_client_secret` en `config.json`. |
| **`Error 403: access_denied`** | La app está en modo **Testing** y tu cuenta no es usuario de prueba, o la app externa no está publicada. Agregá la cuenta o publicá la app. |
| **El disparador no hace nada** | El daemon no está corriendo o el pipe está ocupado. Revisá `app.log`; el disparador intenta levantar el daemon solo (hasta 5 s). Si hay una instancia colgada, cerrala desde el tray o con el Administrador de tareas. |
| **No aparece "Abrir con Go2Drive"** | La extensión no está habilitada, o Explorer cachea el menú. Guardá la configuración, reiniciá el Explorador o volvé a iniciar sesión en Windows. |
| **No aparece en "Aplicaciones predeterminadas"** | Reabrí la ventana de Configuración de Windows o reiniciá Explorer. La app se registra en `RegisteredApplications`; Windows puede tardar en refrescar. |
| **"Tu sesión de Google expiró"** | El token fue revocado o venció. Se borra `token.json` y se relanza el login; vinculá la cuenta de nuevo. |
| **El archivo no se sube** | Extensión deshabilitada, archivo de 0 bytes, temporal de Office (`~$*`), descarga incompleta (`.crdownload`, `.part`) o bloqueado por antivirus. Ver `app.log`. |
| **Se crea otra copia al reabrir un archivo modificado** | Es el comportamiento por defecto. Activá **Sobrescribir archivo en Drive** en *Comportamiento*. |
| **Google rechaza la conversión** | Se reintenta automáticamente sin convertir y se registra el aviso. Revisá el tamaño/complejidad del documento. |
| **En modo archivo único se ignora un archivo** | Ya hay otra subida en curso. Esperá a que termine y volvé a abrirlo. |
| **No aparecen los toasts** | Notificaciones de Windows desactivadas, modo "No molestar" o AUMID no registrado. Revisá `Configuración → Sistema → Notificaciones` y reiniciá la app. |
| **La ventana de configuración está en blanco** | Falta `frontend/dist` o falló Vite. Ejecutá `wails3 task build` (o `wails3 task build DEV=true`) y revisá `app.log`. |
| **El icono del tray se ve borroso** | Los frames de 16/20/24 px se generan con `wails3 generate icons`; regenerá con `wails3 task common:generate:icons` si modificaste el icono. |
| **Sin conexión a internet** | La app verifica `www.googleapis.com:443` con 1,5 s de timeout. Revisá red, proxy o firewall; el toast permite reintentar. |
| **Quedó una instancia colgada** | Tray → **Salir**; si no responde, `.\bin\go2drive.exe --uninstall` o finalizá el proceso desde el Administrador de tareas. |
| **Quiero ver qué pasó** | `%LOCALAPPDATA%\Go2Drive\app.log` y `crash.log`. El log rota a los 5 MB con 2 respaldos. |

---

## Estado, limitaciones y roadmap

### Estado actual

| Área | Estado |
| --- | --- |
| Esqueleto Wails v3, CLI temprano, mutex, Named Pipe con ACK, tray nativo y ventana diferida | ✅ Implementado |
| OAuth2 loopback, refresh, `invalid_grant`, SQLite WAL, SHA-256, `singleflight`, subida multipart/resumable y fallback de conversión | ✅ Implementado |
| Integración Windows (`HKCU`, SendTo, menú contextual, ProgIDs, AUMID, "Aplicaciones predeterminadas") | ✅ Implementado |
| Notificaciones toast con acciones y envío a la Papelera | ✅ Implementado |
| Frontend de 4 pestañas con bindings, autosave y mantenimiento | ✅ Implementado |
| Desinstalación por UI y por `--uninstall` | ✅ Implementado |
| Empaquetado NSIS/MSIX, firma de código y metadatos de producto | 🚧 Configurable, pendiente de completar para distribución pública |

### Limitaciones conocidas

- **Solo Windows.** El código usa Named Pipes, registro, mutex global y APIs Win32; `main.go` y los paquetes que tocan el sistema operativo llevan `//go:build windows`.
- **Una cuenta de Google a la vez.** Cambiar de cuenta revoca la anterior.
- **La cola vive en memoria.** Si cerrás la app con archivos pendientes, se pierden; hay que volver a abrirlos.
- **No vigila carpetas.** No hay sincronización automática de una carpeta completa: la intercepción es por apertura/CLI.
- **Sin historial en modo archivo único.** Es intencional: ese modo prioriza un único archivo en Drive.
- **`UserChoice` es inmutable.** Windows obliga a confirmar la asociación desde Configuración.
- **La UI está en español.** No hay internacionalización todavía.
- **El instalador usa metadatos de plantilla** para empresa, nombre de producto e identificador en `build/config.yml`; la versión ya está fijada en `0.1.0`.
- **Sin licencia definida.** Ver más abajo.

### Ideas para futuras versiones

- Persistir la cola de trabajos pendientes.
- Múltiples cuentas de Google con selector por archivo.
- Vigilancia opcional de carpetas ("todo lo que caiga en Descargas").
- Historial visible en la UI (hoy solo existe el submenú del tray).
- Firma de código y canal de actualización automática.
- Traducción de la interfaz (i18n).

---

## Documentación y licencia

- [`SPEC.md`](SPEC.md) — especificación funcional y técnica completa: alcance, stack, flujos, esquemas, integración con Windows y plan por hitos.
- [`AGENTS.md`](AGENTS.md) — reglas de arquitectura, convenciones obligatorias y comandos de verificación para colaboradores y agentes de IA.

**Licencia:** sin licencia definida todavía. Si querés reutilizar el proyecto, contactá al autor antes de distribuirlo.

---

Hecho con Go, Wails v3 y Google Drive API. Si el proyecto te resulta útil, considerá documentar tu caso de uso o abrir un issue con mejoras y bugs.
