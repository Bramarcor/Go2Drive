# SPEC.md — Go2Drive (Especificación Funcional y Técnica)

> **Versión del documento:** `0.2.1` · **Actualizado:** 2026-12-16
> **Implementación de referencia:** `bin\go2drive.exe` (Go 1.27.5, Wails v3.1.0)
> **Documento vivo:** describe el comportamiento esperado del producto. Si algo no coincide con el código, la fuente de verdad es el código; este documento puede atrasarse respecto de refactors recientes.

## 1. Visión General y Alcance

**Go2Drive** es una aplicación de escritorio residente para Windows 10/11 escrita en **Go + Wails v3** que intercepta la apertura de documentos ofimáticos locales (Word, Excel, PowerPoint y formatos abiertos opcionales), los sube automáticamente a una carpeta organizada en Google Drive y los abre en una pestaña del navegador dentro de Google Docs, Sheets o Slides.

* **Distribución:** ejecutable único portable (`go2drive.exe`, ~26 MB) sin permisos de administrador (`requestedExecutionLevel="asInvoker"`), con aislamiento total de datos por usuario de Windows bajo `%LOCALAPPDATA%\Go2Drive\`.
* **Experiencia de usuario:** sin ventanas intrusivas durante el uso diario; opera silenciosamente desde la bandeja del sistema (*System Tray*) apoyándose en notificaciones nativas interactivas de Windows (Toast).
* **Versión actual:** `0.2.1`. La versión canónica vive en `internal/version/version.go` y se replica en los metadatos de build.

---

## 2. Stack Tecnológico y Dependencias

| Componente | Versión | Uso |
| --- | --- | --- |
| **Go** | `1.26.0` en `go.mod` (validado con `1.27.4`) | Backend completo |
| **Wails** | `v3.1.0` | Ventana WebView2, System Tray, menús, notificaciones |
| **WebView2** | Runtime del sistema | Render del frontend (no se empaqueta Chromium) |
| **Vite** | `8.4.0` (lockfile; rango `^8.2.4`) | Build del frontend |
| **TypeScript** | `4.9.5` (lockfile; rango `^4.9.3`) | Tipado del frontend |
| **`modernc.org/sqlite`** | `v1.63.0` | SQLite puro en Go, sin CGO |
| **`github.com/Microsoft/go-winio`** | `v0.6.4` | Named Pipes |
| **`golang.org/x/sys`** | `v0.50.0` | Registro, mutex, `ShellExecuteW`, `SHFileOperationW` |
| **`golang.org/x/oauth2`** | `v0.38.0` | OAuth2 |
| **`google.golang.org/api`** | `v0.317.0` | Google Drive v3 |
| **`golang.org/x/sync`** | `v0.25.0` | `singleflight` |
| **`go-toast/v2`** | `v2.0.3` (indirecta) | Implementación de toasts usada por Wails |

* **Lenguaje:** Go puro, `CGO_ENABLED=0`, sin dependencias que requieran GCC.
* **Frontend:** Vite + TypeScript vanilla, sin framework de UI. Los bindings se generan con `wails3 generate bindings`.
* **Base de datos:** `modernc.org/sqlite` con `PRAGMA journal_mode=WAL`.
* **IPC/Win32:** `go-winio`, `golang.org/x/sys/windows` y `golang.org/x/sys/windows/registry`.
* **Concurrencia:** `singleflight` para deduplicar carpetas de Drive.
* **Versión:** `internal/version.Version = "0.2.1"`; se registra en `app.log` al arrancar.

---

## 3. Arquitectura de Procesos y Arranque

### 3.1. Ciclo de vida del ejecutable (`main.go`)

El mismo binario cumple tres roles según `os.Args`. **Es obligatorio evaluar los argumentos antes de inicializar `application.New(...)`, WebView2 o SQLite:**

| Rol | Invocación | Comportamiento |
| --- | --- | --- |
| **Disparador CLI** | `go2drive.exe "C:\ruta\archivo.docx"` | Conecta al Named Pipe con timeout de 200 ms; si no hay daemon, lanza `--minimized` y reintenta cada 100 ms hasta 5 s. Envía la ruta y espera el `ACK` para salir. |
| **Daemon residente** | `go2drive.exe` o `go2drive.exe --minimized` | Adquiere el mutex global. Si ya hay una instancia, le envía `CMD_SHOW_CONFIG` y sale. Levanta tray, SQLite, OAuth, cola y pipe. |
| **Desinstalador** | `go2drive.exe --uninstall` | Envía `CMD_QUIT`, espera a que el daemon libere el mutex (hasta 5 s), elimina la integración de `HKCU` y pregunta si borrar los datos locales. |
| **Versión** | `go2drive.exe --version` | Imprime `version.Version` en stdout y sale 0 sin tocar Wails. |
| **Autodiagnóstico** | `go2drive.exe --self-test` | Valida config, SQLite y Named Pipe en un directorio temporal y sale 0 (o 1 si falla) sin UI ni daemon. |

Detalles del disparador:

* La ruta se normaliza a absoluta y se envía como JSON/UTF-8.
* El proceso espera bloqueado el `ACK`; el daemon lo envía **después** de abrir el descriptor del archivo.
* Los argumentos `-Embedding` y `/Embedding` se ignoran: Windows los usa al activar la app desde un toast.

### 3.2. Orden de arranque del daemon

1. `cli.HandleEarlyExit(os.Args[1:])`. Si es un archivo, `--uninstall`, `--version` o `--self-test`, termina sin tocar Wails.
2. Adquiere `Global\Go2DriveSingleInstanceMutex`; si ya existe, pide mostrar la configuración y sale.
3. Crea `%LOCALAPPDATA%\Go2Drive\` y redirige el *crash output* a `crash.log`.
4. Abre `app.log` (rotativo) y carga `config.json` (lo crea con defaults si falta).
5. Escribe `app.ico`, materializa los iconos por familia y sincroniza la integración de Windows.
6. Abre SQLite en WAL e inicializa `auth.Manager` y `drive.Client`.
7. Declara el servicio `Go2DriveUI`, envuelve el servicio de notificaciones como `Go2DriveNotifications` y crea la app de Wails.
8. Construye el notifier, el tray, la ventana diferida, la cola, el Named Pipe y sus handlers.
9. Si no hay sesión y no se arrancó con `--minimized`, lanza el OAuth loopback.
10. `app.Run()` queda bloqueado hasta **Salir** o `CMD_QUIT`.

### 3.3. Servicios y eventos de Wails v3

* **Servicios registrados:** `Go2DriveUI` (`ui.Service`) y `Go2DriveNotifications` (wrapper del servicio oficial de notificaciones). No existen `ConfigService`, `HistoryService`, `AuthService` ni `SystemService` como servicios separados.
* **Métodos de UI:** configuración, login/logout, estado de cuenta, pausa, historial, navegadores detectados, apertura de carpeta/settings y reset de integración.
* **Eventos:** `auth:changed`, `history:updated`, `config:updated` e `interception:changed`.
* **Ventana diferida:** no se crea WebView2 hasta que el usuario abre la configuración. Al cerrar con la `X`, `WindowClosing` + `Hide()` + `e.Cancel()` la oculta; `DisableQuitOnLastWindowClosed` evita que el daemon muera.
* **Estabilidad:** `PanicHandler` de Wails y `recover()` por job en la cola evitan que un fallo de UI/toast tumbe el daemon.

---

## 4. Resiliencia y Manejo de Casos Borde

* **Archivos temporales de correo/mensajería:** el `ACK` se envía solo después de abrir el descriptor, para que Outlook, Teams o WhatsApp no borren el adjunto de `%TEMP%` antes de leerlo.
* **Filtros de exclusión:** ignora `~$*`, `.tmp`, `.crdownload`, `.part`, archivos de 0 bytes y extensiones deshabilitadas.
* **Archivos bloqueados:** 3 reintentos con espera de 300 ms antes de notificar error.
* **Cola:** FIFO en memoria de 256 elementos con 3 workers. Si se llena, descarta el archivo y notifica.
* **Modo archivo único:** un slot exclusivo garantiza una sola subida a la vez; el resto se descarta con aviso.
* **Carpetas duplicadas en Drive:** toda resolución o creación de carpetas se ejecuta dentro de `singleflight.Group` con claves por cuenta y ruta:
  * Raíz: `account_email + ":" + root_folder_name`.
  * Subcarpeta de fecha: `account_email + ":" + root_folder_name + "/" + subName`.
  * Modo archivo único: `account_email + ":single-file:" + rootFolderID + "/" + folderName`.
* **Fallback de conversión:** si Drive rechaza la conversión con HTTP 400/403 (límites de tamaño, celdas o complejidad), se reintenta sin convertir y se marca `FallbackOriginal`.
* **`webViewLink` vacío:** se resuelve con `files.get`; si también falla, se usa `https://drive.google.com/open?id=<fileID>`.
* **`invalid_grant` / 401:** se elimina `token.json`, se notifica la expiración, se mantiene el archivo retenido y se relanza el OAuth.
* **Sin conectividad:** chequeo TCP a `www.googleapis.com:443` con timeout de 1,5 s; el toast de error permite reintentar.
* **Panic isolation:** cada job de la cola corre en un `recover()`; un fallo de post-acción no mata el proceso.
* **Limitación conocida:** la cola y los archivos retenidos viven en memoria; un cierre abrupto los pierde.

---

## 5. Flujo Completo de Procesamiento

Al recibir una ruta válida por el Named Pipe:

1. **Validación inicial:** verifica que la interceptación no esté pausada, aplica filtros y adquiere lectura del archivo con reintentos. Recién entonces envía `ACK`.
2. **Control de sesión:** si no hay token válido, retiene el archivo abierto, lo encola para onboarding, abre el OAuth loopback y lo procesa al completar el login (`DrainOnboardingFiles`).
3. **Huella digital:** calcula `SHA-256`, tamaño, nombre, extensión y `account_email`.
4. **Caché anti-duplicados:** busca por `(sha256, file_name, account_email)`.
   * Si existe: no sube y usa el `web_view_link` guardado.
   * Si el mismo contenido aparece con otro nombre: lo trata como archivo nuevo.
5. **Política de archivos modificados:** si `overwrite_modified_files` está activo, busca por `(file_name, target_folder_id, account_email)` y usa `files.Update` para conservar el enlace. Si está desactivado, crea una copia nueva con `files.Create`.
6. **Carpeta destino:** verifica que `root_folder_id` exista y no esté en la papelera; si falta, la recrea y persiste el ID. Si `date_subfolders_enabled` está activo, resuelve la subcarpeta con `singleflight`:
   * `daily`: `YYYY-MM-DD`
   * `weekly`: `YYYY-Www` (semana ISO)
   * `monthly`: `YYYY-MM`
7. **Subida y conversión:** decide según `convert_to_google_format` y `auto_convert_legacy_formats` (`.doc`, `.xls`, `.ppt`). Usa multipart (`< 5 MB`) o resumable (`>= 5 MB`, chunks de 5 MB). Aplica fallback al formato original si la conversión falla.
8. **Historial:** inserta o actualiza la fila en `history.db`, salvo en modo archivo único, y refresca el submenú **Últimos archivos** del tray.
9. **Post-acciones:** abre el navegador con `?authuser=<email>`, copia el enlace limpio al portapapeles y/o envía el original a la Papelera de Windows, según la configuración.

### 5.1. Modo archivo único (`single_file_mode`)

1. Omite SHA-256, caché, política de sobrescritura e historial.
2. El destino es `<root_folder_name>/<single_file_folder_name>` (por defecto `Archivo actual`).
3. Lista los archivos de esa subcarpeta, crea el nuevo y envía los anteriores a la **papelera de Google Drive** (`files.update` con `trashed=true`), no los borra definitivamente.
4. Solo permite una subida simultánea; si se abre otro archivo, se descarta con el aviso *"Modo archivo único: ya se está subiendo otro archivo"*.
5. Las post-acciones (navegador, portapapeles, papelera local) se mantienen.

---

## 6. Almacenamiento Local (`%LOCALAPPDATA%\Go2Drive\`)

| Archivo / carpeta | Contenido |
| --- | --- |
| `config.json` | Configuración del usuario, escritura atómica. |
| `history.db` (+ `-wal`, `-shm`) | Historial y caché anti-duplicados. |
| `token.json` | Token OAuth con `account_email`, escritura atómica. |
| `update-state.json` | Estado del updater: versión omitida y aviso único por versión. |
| `app.log` (+ `.1`, `.2`) | Log rotativo de 5 MB con 2 respaldos. |
| `crash.log` | Volcados de pánicos de runtime (sin consola por `-H windowsgui`). |
| `app.ico` | Icono para registro, accesos y toasts. |
| `icons\` | Iconos `.ico` por familia para el Explorador. |

### 6.1. Esquema SQLite (`history.db`)

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;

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

* `SetMaxOpenConns(1)` serializa las escrituras.
* `PRAGMA user_version` controla la migración. La versión 1 reconstruye tablas viejas cuya clave única no incluía `file_name`.
* Claves de consulta: `LookupByHashAndName`, `LookupByNameFolderAccount`, `RecentFiles` y `DeleteAll`.

### 6.2. Esquema `config.json`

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
  "custom_client_secret": "",
  "auto_check_updates": true,
  "update_channel": "stable"
}
```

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
| `trash_local_after_upload` | `false` | Enviar el original a la Papelera de Windows. |
| `start_with_windows` | `true` | Crear el valor `Run` de `HKCU`. |
| `context_menu_enabled` | `true` | Registrar "Abrir con Go2Drive". |
| `sendto_shortcut_enabled` | `true` | Crear el acceso de "Enviar a". |
| `custom_client_id` | `""` | Sobreescribe el `client_id` embebido. |
| `custom_client_secret` | `""` | Sobreescribe el `client_secret` embebido. |
| `auto_check_updates` | `true` | Buscar actualizaciones automáticamente. |
| `update_channel` | `"stable"` | Canal de actualizaciones (`stable`). |

Extensiones soportadas: `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`, `.csv`, `.ods`, `.odt`, `.odp`, `.rtf`. Por defecto solo vienen activas las 6 de Office.

Al guardar desde la UI, `normalizeConfig` recorta espacios, valida `date_subfolder_mode`, normaliza las extensiones (minúsculas, punto inicial, solo soportadas, sin duplicados), sanea `single_file_folder_name` (barras a `-`, máximo 120 caracteres) y limpia `root_folder_id` si cambió el nombre de la carpeta raíz.

---

## 7. Integración Nativa con Windows (`HKEY_CURRENT_USER`)

Todas las modificaciones se hacen bajo `HKCU`, sin elevación UAC:

| Funcionalidad | Implementación |
| --- | --- |
| **Inicio automático** | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` → `Go2Drive = "<exe>" --minimized` |
| **Menú contextual** | `HKCU\Software\Classes\SystemFileAssociations\.ext\shell\OpenInGo2Drive` con etiqueta, `Icon` y `command = "<exe>" "%1"` |
| **"Enviar a"** | `%APPDATA%\Microsoft\Windows\SendTo\Abrir con Go2Drive.lnk`, creado con `WScript.Shell` vía PowerShell oculto |
| **Programa predeterminado** | `HKCU\Software\RegisteredApplications` → `Software\Go2Drive\Capabilities`; `Capabilities\FileAssociations`; ProgIDs `Go2Drive.Document`, `Go2Drive.Document.Word`, `Go2Drive.Document.Excel` y `Go2Drive.Document.PowerPoint` con `DefaultIcon` y `shell\open\command`; `Applications\<exe>` con `SupportedTypes`; `App Paths`; `OpenWithProgids` y `OpenWithList` |
| **Aplicaciones predeterminadas** | Windows protege `UserChoice`. El botón de la UI abre `ms-settings:defaultapps?registeredAppUser=Go2Drive` para que el usuario confirme. |
| **Notificaciones Toast (`AUMID`)** | `HKCU\Software\Classes\AppUserModelId\Go2Drive.App` con `DisplayName = "Go2Drive"` e `IconUri` apuntando a `%LOCALAPPDATA%\Go2Drive\app.ico` |
| **Papelera** | `SHFileOperationW` con `FO_DELETE`, `FOF_ALLOWUNDO` y `FOF_NOCONFIRMATION` |

### 7.1. Desinstalación

`go2drive.exe --uninstall` y el botón de la UI eliminan: valor `Run`, menús contextuales de todas las extensiones soportadas, acceso de SendTo, valor de `RegisteredApplications`, AUMID, árbol `Software\Go2Drive`, ProgIDs, `Applications\<exe>`, `App Paths` y entradas propias de `OpenWithProgids/List`.

Luego:

* `--uninstall` espera a que el daemon libere el mutex (máx. 5 s).
* Si existe `%LOCALAPPDATA%\Go2Drive`, pregunta si borrarla.
* Si se conserva, desactiva `start_with_windows`, `context_menu_enabled` y `sendto_shortcut_enabled` para no recrear la integración en el próximo arranque.
* No borra el `.exe` ni los archivos de Google Drive.

---

## 8. Seguridad y Google Cloud

* **Scope OAuth 2.0:** `https://www.googleapis.com/auth/drive.file`. Go2Drive solo accede a archivos y carpetas que él mismo crea o abre.
* **Flujo:** OAuth loopback en `http://127.0.0.1:<puerto>/callback`, con `state` aleatorio, `access_type=offline`, timeout de 5 minutos y página de resultado propia.
* **Credenciales:** `client_id` y `client_secret` embebidos con `-ldflags -X` al compilar. `custom_client_id` / `custom_client_secret` en `config.json` los sobreescriben por máquina.
* **Token:** se guarda en `token.json` junto con `account_email`; el refresh se persiste de forma atómica.
* **IPC local:** el Named Pipe `\\.\pipe\Go2DrivePipe` se crea con DACL explícita `D:P(A;;GA;;;OW)(A;;GA;;;BA)(A;;GA;;;SY)` (usuario propietario, Administradores y SYSTEM) y rechaza clientes remotos, para que ninguna otra cuenta local pueda inyectar rutas ni cerrar el daemon. El nombre del pipe es público: la autorización no depende de mantenerlo en secreto.
* **Tipo de cliente:** OAuth **Desktop app**. El `client_secret` de una app instalada no es confidencial: viaja en el binario y puede extraerse. No da acceso a la cuenta de Google del desarrollador.
* **Cada usuario tiene su propia sesión:** al compartir el `.exe` se comparten las credenciales de la *aplicación*, no el token ni la cuenta. Cada usuario genera su propio `token.json` y su carpeta `Go2Drive` en su Drive.

### 8.1. Estado de la pantalla de consentimiento

| Estado | Quién puede autorizar | Consideraciones |
| --- | --- | --- |
| **Internal** | Solo cuentas del mismo Google Workspace | Sin verificación ni límite de 100. |
| **External + Testing** | Solo usuarios de prueba agregados a mano | Máximo 100; Google hace expirar el refresh token a los 7 días. |
| **External + Production** | Cualquier cuenta de Google | Recomendado para distribuir; con `drive.file` normalmente no requiere verificación. |

* Sin credenciales válidas, `StartLoginFlow` devuelve `ErrMissingCredentials` y no abre el navegador.
* `invalid_grant` o HTTP 401 eliminan el token y relanzan el login.
* No hay telemetría ni servidores propios: la app solo habla con las APIs de Google.

---

## 9. Interfaces de Usuario (Wails v3)

### 9.1. Menú de la bandeja

* **Abrir configuración** (clic izquierdo, doble clic o ítem del menú).
* **Últimos archivos:** submenú con los 5 documentos recientes; al hacer clic abre su enlace en Drive.
* **Pausar interceptación:** checkbox nativo; suspende el procesamiento y actualiza el tooltip. El estado no persiste al reiniciar.
* **Salir:** cierra el pipe, la cola, SQLite, libera el mutex y llama a `app.Quit()`.

### 9.2. Ventana de configuración (4 pestañas)

La ventana se crea de forma diferida y los cambios se guardan solos ~300 ms después de la última edición.

1. **Cuenta:** estado de sesión, email, *Vincular/Cambiar cuenta*, *Cerrar sesión* (revoca el token) y *Pausar interceptación*.
2. **Destino en Drive:** nombre de la carpeta raíz, subcarpetas por fecha y frecuencia (diaria, semanal, mensual).
3. **Comportamiento y formatos:** modo archivo único + nombre de subcarpeta; formato original vs. Google; conversión automática de `.doc/.xls/.ppt`; crear copia vs. sobrescribir; copiar enlace; mover el original a la Papelera.
4. **Sistema, extensiones y navegador:** navegador/perfil detectado o predeterminado del sistema; inicio con Windows; menú contextual; "Enviar a"; botón de aplicaciones predeterminadas; 11 extensiones; limpiar historial; abrir carpeta de datos; restablecer integración con opción de borrar datos.

### 9.3. Notificaciones

* **Progreso:** *"Subiendo archivo..."*.
* **Éxito:** *"Listo: <archivo>"* con acción **Copiar enlace**; el cuerpo abre el documento.
* **Error:** toast con **Reintentar** cuando el fallo es recuperable.
* **Sesión expirada / sin conexión:** avisos específicos.
* **Modo archivo único:** aviso cuando ya hay una subida en curso.

---

## 10. Estado de Implementación (v0.2.0)

| Hito / área | Estado |
| --- | --- |
| **1. Esqueleto Wails v3, CLI temprano, mutex, Named Pipe con ACK, tray nativo y ventana diferida** | ✅ Implementado |
| **2. OAuth2 loopback, `invalid_grant`, SQLite WAL, SHA-256, `singleflight`, subida multipart/resumable y fallback** | ✅ Implementado |
| **3. Integración Windows (`HKCU`, SendTo, menú contextual, ProgIDs, AUMID, "Aplicaciones predeterminadas") y notificaciones toast** | ✅ Implementado |
| **4. Frontend de 4 pestañas, bindings, autosave, desinstalación por UI/CLI y build de release** | ✅ Implementado |
| **5. Sistema de actualizaciones (feed firmado, descarga, UI/tray y swap in-place)** | ✅ Implementado (Hitos 2-3; ver [`UPDATES.md`](UPDATES.md)) |
| **Pipeline de release en GitHub Actions (`version:check`, `release:prepare`, `release.yml`)** | ✅ Implementado y validado (Hito 4): `v0.2.0` y `v0.2.1` publicados y auto-actualización `0.2.0 → 0.2.1` verificada |
| **Sitio GitHub Pages (`docs/`) y política de privacidad** | ✅ Publicado: <https://bramarcor.github.io/Go2Drive/> |
| **Empaquetado NSIS/MSIX, firma de código y metadatos de producto definitivos** | 🚧 Metadatos y sitio listos; firma Authenticode no implementada (binarios sin firma) y sin instalador definitivo |

### 10.1. Limitaciones conocidas

* Solo Windows 10/11; usa Named Pipes, registro, mutex global y APIs Win32.
* Una sola cuenta de Google a la vez.
* La cola vive en memoria: un cierre abrupto pierde archivos pendientes.
* No vigila carpetas; la intercepción es por apertura o CLI.
* El modo archivo único no usa historial ni deduplicación.
* La UI está en español y no tiene i18n.
* Sin instalador definitivo ni firma de código (los binarios se publican sin firma Authenticode; SmartScreen o Smart App Control pueden advertir); los metadatos de producto son `Bramarcor` / `Go2Drive` / `com.bramarcor.go2drive` y la licencia es MIT.

### 10.2. Próximos pasos

* Persistir la cola de trabajos pendientes.
* Soportar múltiples cuentas de Google.
* Vigilancia opcional de carpetas.
* Historial visible en la UI.
* Instalador definitivo (la firma Authenticode no está implementada).
* Internacionalización de la interfaz.

### 10.3. Sistema de actualizaciones (implementado en `main`)

El diseño completo está en [`UPDATES.md`](UPDATES.md). Resumen de las decisiones ya tomadas:

* Se usa el updater nativo de Wails v3 (`app.Updater`), que reutiliza el mismo binario como helper de swap: no agrega un `.exe` auxiliar ni requiere CGO.
* El `.exe` se reemplaza **en su ruta actual**. Las asociaciones HKCU, el Run key, SendTo y los ProgIDs apuntan a `os.Executable()`, así que no hay que reinstalar ni reescribir el registro.
* El feed es un manifest público (`stable.json`) con digest SHA-256 y firma Ed25519; la clave privada nunca se commitea y la pública se embebe en el binario.
* El proyecto vive en **GitHub público** (`Bramarcor/Go2Drive`): el feed (`stable.json` + `stable.json.sig`) y los binarios se publican como **GitHub Releases** desde **GitHub Actions**. Los binarios se publican sin firma Authenticode; la integridad se protege con SHA-256 y la firma Ed25519 del manifest. La antigua rama huérfana `releases` de GitLab (archivo histórico de `v0.1.0`) fue eliminada (ver [`RELEASING.md`](RELEASING.md) y [`UPDATES.md`](UPDATES.md)).
* Sitio público en GitHub Pages (`docs/`): <https://bramarcor.github.io/Go2Drive/> con inicio, guía de uso, descarga y privacidad (`PRIVACY.md`).
* **Invariante:** `updater.HandleHelperMode()` debe ejecutarse antes del mutex de instancia única en `main.go`.
* El binario `0.1.0` no incluye updater; la primera actualización a `0.2.0` se instala manualmente una sola vez.
* Integración Hito 3: `internal/update.Manager` centraliza estado persistente (`update-state.json`), skip, notificación única y ticker propio; la UI expone la tarjeta **Actualizaciones** y el tray/toast abren esa tarjeta sin reiniciar. `Queue.Busy()` + confirmación protegen subidas en curso, y una carpeta no escribible cae en descarga manual. Decisiones detalladas en [`UPDATES.md`](UPDATES.md) §11.

---

## 11. Build, Versión y Release

### 11.1. Versión

* Fuente canónica en Go: `internal/version/version.go` (`0.2.1`).
* Réplicas que deben mantenerse sincronizadas (validadas por `wails3 task version:check`):
  * `build/config.yml`
  * `frontend/package.json` y `frontend/package-lock.json`
  * `build/windows/info.json`
  * `build/windows/wails.exe.manifest`
  * `build/windows/msix/app_manifest.xml` y `template.xml` (`X.Y.Z.0`)
  * `build/windows/nsis/wails_tools.nsh`
  * `build/linux/nfpm/nfpm.yaml`
  * `build/darwin/*.plist` y `build/ios/*.plist` (`Info.dev` de iOS usa `X.Y.Z-dev` en `CFBundleShortVersionString`)
  * `build/android/app/build.gradle` (`versionName`; `versionCode` se incrementa manualmente)
* Cada versión nueva requiere `release-notes/vX.Y.Z.md` y se publica con tag `vX.Y.Z` según [`RELEASING.md`](RELEASING.md).
* El módulo Go compilado localmente muestra `(devel)` en `go version -m`; la versión real se registra en `app.log` al arrancar el daemon.

### 11.2. Comandos

```powershell
# Build de producción (credenciales desde .env o variables de entorno)
wails3 task build

# Build de desarrollo
wails3 task build DEV=true

# Verificación
wails3 generate bindings
go vet ./...
go test ./...

# Verificación de versión y preparación de release
wails3 task version:check
wails3 task release:prepare VERSION=0.2.0
```

* Salida: `bin\go2drive.exe`.
* Credenciales: `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET`; `wails3 task build` lee `.env` automáticamente y las embebe con `-X`.
* Un `go build -ldflags="-H windowsgui"` sin credenciales deja `REPLACE_WITH_CLIENT_ID` y el login falla con `401 invalid_client`.
* El instalador NSIS es opcional (`wails3 task windows:package INSTALL_SCOPE=user`) y requiere `makensis`.

Los detalles completos de importación, build, distribución y uso están en [`README.md`](README.md). El proceso de publicación de releases en GitHub está en [`RELEASING.md`](RELEASING.md).
