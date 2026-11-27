# SPEC.md — Go2Drive (Especificación Funcional y Técnica)

## 1. Visión General y Alcance
**Go2Drive** es una aplicación de escritorio residente para Windows 10/11 escrita en **Go + Wails v3** que intercepta la apertura de documentos ofimáticos locales (Word, Excel, PowerPoint y formatos abiertos opcionales), los sube automáticamente a una carpeta organizada en Google Drive y los abre en una pestaña del navegador dentro de Google Docs, Sheets o Slides.

* **Distribución:** Ejecutable único portable (`Go2Drive.exe`, ~18 MB) sin permisos de administrador (`PrivilegesRequired=lowest`), con aislamiento total de datos por usuario de Windows bajo `%LOCALAPPDATA%\Go2Drive\`.
* **Experiencia de usuario:** Sin ventanas intrusivas durante el uso diario; opera silenciosamente desde la bandeja del sistema (*System Tray*) apoyándose en notificaciones nativas interactivas de Windows (Toast).

---

## 2. Stack Tecnológico y Dependencias Exactas (Wails v3)

* **Lenguaje:** Go 1.24+ (`CGO_ENABLED=0` soportado en Wails v3.1+).
* **Framework Desktop & GUI:** `github.com/wailsapp/wails/v3/pkg/application` (Wails v3.0 / v3.1+ sobre Edge WebView2 nativo de Windows, con frontend HTML/CSS/TypeScript o Vanilla JS).
  * **System Tray Nativo:** `app.SystemTray.New()` y `app.Menu.New()` integrados en Wails v3 (soporta menús dinámicos, iconos de alta densidad DPI, recuperación tras reinicio de `explorer.exe` y eventos de clic izquierdo/derecho sin conflictos de hilos Win32).
  * **Notificaciones Nativas:** `github.com/wailsapp/wails/v3/pkg/services/notifications` (servicio oficial de notificaciones de Wails v3) complementado con registro `AUMID` en `HKCU` para acciones rápidas.
* **Google Drive & OAuth2:** `google.golang.org/api/drive/v3` y `golang.org/x/oauth2/google`.
* **Base de datos local:** `modernc.org/sqlite` (SQLite puro en Go sin dependencias C, configurado con `PRAGMA journal_mode=WAL`).
* **IPC, Registro y Win32 APIs específicas:**
  * `github.com/Microsoft/go-winio` (Named Pipes `\\.\pipe\Go2DrivePipe`).
  * `golang.org/x/sys/windows` y `golang.org/x/sys/windows/registry` (Mutex global, claves `HKCU`, envío a Papelera mediante `SHFileOperationW`).
* **Control de concurrencia:** `golang.org/x/sync/singleflight` (prevención de condiciones de carrera al crear carpetas en Drive).

---

## 3. Arquitectura de Procesos y Arranque Ultrarrápido

### 3.1. Ciclo de Vida Dual del Ejecutable (`main.go`)
El mismo binario `Go2Drive.exe` cumple tres roles diferenciados según `os.Args`. **Es obligatorio evaluar los argumentos antes de inicializar `application.New(...)`, WebView2 o SQLite:**

1. **Modo Disparador / CLI (`Go2Drive.exe "C:\ruta\archivo.docx"`):**
   * Si `len(os.Args) > 1` y el argumento no es `--minimized` ni `--uninstall`:
   * Intenta conectarse a `\\.\pipe\Go2DrivePipe` con un *timeout* de `200ms`.
   * Si el *Named Pipe* no responde (el *daemon* no está corriendo), lanza una instancia hija de sí mismo con el flag `--minimized` en segundo plano y reintenta conectarse al *pipe* cada `100ms` durante hasta `5 segundos`.
   * Envía la ruta absoluta del archivo (codificada en JSON/UTF-8) y **espera bloqueado hasta recibir el mensaje `ACK`** del proceso principal.
   * Al recibir `ACK`, ejecuta `os.Exit(0)` inmediatamente (< 15 ms de vida útil).
2. **Modo Desinstalador (`Go2Drive.exe --uninstall`):**
   * Envía comando `CMD_QUIT` al *Named Pipe* si hay una instancia activa, elimina todas las claves de registro creadas en `HKCU`, borra el acceso directo de `SendTo` y finaliza.
3. **Modo Daemon Residente (`Go2Drive.exe` o `Go2Drive.exe --minimized`):**
   * Adquiere el *Mutex* global de Windows (`Global\Go2DriveSingleInstanceMutex`). Si ya existe, envía `CMD_SHOW_CONFIG` por el *Named Pipe* a la instancia activa y sale.
   * Registra el `AUMID` (`Go2Drive.App`) en `HKCU` para notificaciones interactivas con identidad propia.
   * Inicializa SQLite (`WAL`), el cliente OAuth, la cola de procesamiento y el servidor *Named Pipe*.
   * Crea la instancia de Wails v3 (`application.New(...)`) registrando los servicios (`ConfigService`, `HistoryService`, `AuthService`, `SystemService`) y configura el **System Tray nativo** (`app.SystemTray.New()`).
   * **Optimización de memoria (Lazy Window):** Si se inició con `--minimized`, la ventana de configuración no se muestra (o se crea bajo demanda al hacer clic en *"Abrir configuración"*), manteniendo el consumo en reposo por debajo de ~25 MB de RAM. Cuando la ventana existe, registra un hook en `events.Common.WindowClosing` que llama a `window.Hide()` y `e.Cancel()` para evitar destruir el proceso al cerrar con la `X`.

---

## 4. Resiliencia y Manejo de Casos Borde

* **Archivos temporales de clientes de correo/mensajería (Outlook, Teams, WhatsApp Desktop):**
  * El *daemon* responde `ACK` por el *Named Pipe* **únicamente después** de haber abierto el descriptor de archivo o haberlo copiado a un búfer/directorio temporal seguro, garantizando que la aplicación origen no elimine el archivo de `%TEMP%` antes de leerlo.
* **Filtros de exclusión y archivos bloqueados:**
  * Ignora silenciosamente archivos temporales de Office (`~$*`), descargas incompletas (`.crdownload`, `.tmp`, `.part`) y archivos de `0 bytes`.
  * Si el archivo está bloqueado por el navegador o antivirus al terminar una descarga, aplica **3 reintentos con espera de `300ms`** antes de notificar error.
* **Concurrencia de subidas:**
  * Cola FIFO en memoria con un *worker pool* limitado a **3 subidas simultáneas**.
* **Prevención de carpetas duplicadas en Drive (`singleflight`):**
  * Google Drive permite carpetas con nombres duplicados dentro del mismo padre. Toda resolución o creación de subcarpetas por fecha se ejecuta dentro de `singleflight.Group` indexado por `account_email + ":" + target_folder_path`, garantizando que subidas concurrentes reutilicen el mismo `folder_id`.
* **Fallback ante límites de conversión de Google Drive:**
  * Si la subida con conversión a Google Docs/Sheets/Slides falla con HTTP `400` o `403` (por exceder límites de tamaño, celdas o complejidad), la app reintenta automáticamente subiendo el archivo en su **formato original** sin convertir y notifica al usuario (*"Subido sin convertir por límite de tamaño de Google"*).
* **Expiración o revocación de sesión (`invalid_grant`):**
  * Si la API de Google devuelve `invalid_grant` o HTTP `401` tras intentar refrescar el token, la app elimina automáticamente `token.json`, notifica *"Tu sesión de Google expiró"* y dispara el flujo de *onboarding* OAuth reteniendo el archivo en cola.
* **Chequeo rápido de conectividad:**
  * Antes de iniciar operaciones de red, verifica conectividad TCP rápida (`www.googleapis.com:443` con timeout de `1.5s`). Si falla, notifica *"Sin conexión a internet"* con acción de reintento.

---

## 5. Flujo Completo de Procesamiento de Archivos

Al recibir una ruta válida por el *Named Pipe*:

1. **Validación inicial:** Verifica que la interceptación no esté pausada, aplica filtros de exclusión (`~$*`, `.tmp`, etc.) y adquiere lectura del archivo (con reintentos ante bloqueo). Envía `ACK` al proceso disparador.
2. **Control de sesión (Onboarding automático):** Si no existe `token.json` válido, encola la ruta en memoria, abre el flujo OAuth loopback local (`http://127.0.0.1:<puerto_libre>/callback`) en el navegador y, al completarse el login, retoma el procesamiento automáticamente.
3. **Cálculo de huella digital:** Calcula `SHA-256` del archivo y obtiene `account_email`.
4. **Caché anti-duplicados y política de archivos modificados (SQLite):**
   * Busca coincidencia exacta por `(sha256, file_name, account_email)`:
     * **Si existe:** Omite la subida, notifica *"Abriendo desde Drive..."* y salta al paso 7 usando el `web_view_link` guardado.
     * **Si el mismo contenido aparece con otro nombre:** lo trata como un archivo nuevo (sube una copia con el nombre actual) en lugar de reutilizar la copia anterior.
   * Si no coincide el hash, verifica si existe un registro previo con el mismo `(file_name, target_folder_id, account_email)` y si está activa la opción `overwrite_modified_files`:
     * **Si está activa:** Ejecuta `files.Update` sobrescribiendo el contenido del `drive_file_id` existente (manteniendo la misma URL en Drive).
     * **Si está desactivada (por defecto):** Crea un archivo nuevo mediante `files.Create`.
5. **Resolución de carpeta destino (protegido con `singleflight`):**
   * Verifica que `root_folder_id` exista y no esté en la papelera de Drive (`trashed = false`); si fue eliminada, la recrea y actualiza `config.json`.
   * Si `date_subfolders_enabled` es `true`, busca o crea la subcarpeta según `date_subfolder_mode`:
     * `daily`: `YYYY-MM-DD`
     * `weekly`: `YYYY-Www`
     * `monthly`: `YYYY-MM`
6. **Subida y conversión:**
   * Evalúa conversión según `convert_to_google_format` y `auto_convert_legacy_formats` (`.doc`, `.xls`, `.ppt`).
   * Usa subida *Multipart* (`< 5 MB`) o *Resumable* (`>= 5 MB`, manejado automáticamente por el SDK de Google Drive en Go).
   * Aplica *fallback* a formato original si falla la conversión por límites de Drive.
   * Inserta/actualiza el registro en `history.db` y actualiza dinámicamente el submenú *"Últimos archivos"* del System Tray.
7. **Apertura en navegador y post-acciones:**
   * Construye la URL añadiendo `?authuser=<account_email>` al `webViewLink`.
   * Lanza el navegador configurado (`[browser_binary_path] --profile-directory="[browser_profile_dir]" "[URL]"`) o el predeterminado del sistema.
   * Si `copy_link_to_clipboard` está activo, copia el `webViewLink` limpio al portapapeles de Windows.
   * Si `trash_local_after_upload` está activo, envía el archivo local a la Papelera de reciclaje mediante Win32 `SHFileOperationW` (`FO_DELETE` + `FOF_ALLOWUNDO` + `FOF_NOCONFIRMATION`).

### 5.1. Modo archivo único (`single_file_mode`)

Cuando `single_file_mode` está activo, el flujo cambia para mantener **un solo archivo** en Drive:

1. Se omiten por completo el cálculo de `SHA-256`, la búsqueda en caché y toda lectura/escritura en `history.db` (incluido el submenú *Últimos archivos* del System Tray).
2. El destino es siempre la subcarpeta `<root_folder_name>/<single_file_folder_name>` (`single_file_folder_name` por defecto `Archivo actual`). No se aplican `date_subfolders_enabled` ni `overwrite_modified_files`.
3. Antes de subir se listan los archivos de esa subcarpeta; tras crear el archivo nuevo, los anteriores se envían a la **papelera de Google Drive** (`files.update` con `trashed=true`), no se borran definitivamente.
4. Solo se permite una subida simultánea en este modo: si se abre otro archivo mientras hay una subida en curso, se descarta y se muestra el aviso *"Modo archivo único: ya se está subiendo otro archivo"*.
5. El resto de las post-acciones (apertura en el navegador, copiar enlace, papelera local) se mantienen.

---

## 6. Almacenamiento Local (`%LOCALAPPDATA%\Go2Drive\`)

* `config.json`: Configuración de usuario.
* `history.db`: Base de datos SQLite en modo `WAL`.
* `token.json`: Token OAuth individual del usuario.
* `app.log`: Log rotativo (máximo 5 MB, 2 respaldos) para diagnóstico.

### 6.1. Esquema SQLite (`history.db`)
```sql
PRAGMA journal_mode = WAL;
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

CREATE INDEX IF NOT EXISTS idx_hash_account ON uploaded_files(sha256, account_email);
CREATE INDEX IF NOT EXISTS idx_name_folder_account ON uploaded_files(file_name, target_folder_id, account_email);
CREATE INDEX IF NOT EXISTS idx_uploaded_at ON uploaded_files(uploaded_at DESC);
```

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
  "custom_client_secret": ""
}
```

---

## 7. Integración Nativa con Windows (`HKEY_CURRENT_USER`)

Todas las modificaciones del sistema se realizan exclusivamente bajo `HKCU` (sin elevación UAC):

| Funcionalidad | Implementación Técnica en Windows |
| --- | --- |
| **Inicio automático** | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` → Valor `Go2Drive` = `"<ruta_exe>" --minimized` |
| **Menú contextual (Clic derecho)** | `HKCU\Software\Classes\SystemFileAssociations\.ext\shell\OpenInGo2Drive` con `Icon` y `command` = `"<ruta_exe>" "%1"` |
| **Acceso directo "Enviar a" (Win 11)** | Crea `Abrir con Go2Drive.lnk` dentro de `%APPDATA%\Microsoft\Windows\SendTo` apuntando a `<ruta_exe>`. Aparece en el menú contextual de primer nivel de Windows 10 y 11. |
| **Doble clic (Predeterminado)** | Registra la app en `HKCU\Software\RegisteredApplications` y `HKCU\Software\Classes\Go2Drive.Document`. Debido a la protección `UserChoice` de Windows 10/11, al pulsar el botón en la UI se abre `ms-settings:defaultapps?registeredAppUser=Go2Drive` para que el usuario confirme la asociación. |
| **Notificaciones Toast (`AUMID`)** | Registra `HKCU\Software\Classes\AppUserModelId\Go2Drive.App` con `DisplayName = "Go2Drive"` e `IconUri` apuntando al icono extraído en `%LOCALAPPDATA%\Go2Drive\app.ico`. |

---

## 8. Seguridad y Google Cloud

* **Scope OAuth 2.0:** `https://www.googleapis.com/auth/drive.file` (acceso restringido únicamente a carpetas y archivos creados/abiertos por Go2Drive).
* **Credenciales:** `client_id` y `client_secret` embebidos mediante `ldflags` en compilación, con soporte opcional de sobreescritura mediante `custom_client_id` y `custom_client_secret` en `config.json`.
* **Tipo de pantalla OAuth:** Configurada como **Interno** para organizaciones Google Workspace (sin advertencia de app no verificada ni límite de 100 usuarios) o **Producción** para uso general.

---

## 9. Interfaces de Usuario (Wails v3)

### 9.1. Menú de Bandeja del Sistema (`app.SystemTray.New()`)
* **Abrir configuración** (acción principal al hacer clic izquierdo o doble clic en el icono).
* **Últimos archivos** → Submenú dinámico reconstruido al actualizar `history.db` con los últimos 5 documentos (abre su URL en el navegador).
* **Pausar interceptación** → `AddCheckbox` nativo de Wails v3 para suspender/reanudar temporalmente el procesamiento.
* **Salir** → Cierra ordenadamente el servidor *Named Pipe*, SQLite y llama a `app.Quit()`.

### 9.2. Ventana de Configuración Wails v3 (4 Pestañas)
1. **Cuenta:** Estado de sesión, `account_email`, botón *Vincular / Cambiar cuenta*, botón *Cerrar sesión* (revoca token y elimina `token.json`).
2. **Destino en Drive:** Nombre de carpeta raíz, checkbox *Organizar en subcarpetas por fecha* + selector (`Diaria`, `Semanal`, `Mensual`).
3. **Comportamiento y Formatos:**
   * Checkbox: *Modo archivo único* + campo editable con el nombre de la subcarpeta (por defecto `Archivo actual`). Mantiene un solo archivo en Drive y envía el anterior a la papelera de Drive; no usa historial ni detección de duplicados.
   * Radio: *Mantener formato original* vs. *Convertir siempre a formato Google*.
   * Checkbox: *Convertir automáticamente formatos antiguos (.doc, .xls, .ppt)*.
   * Radio: *Al volver a abrir un archivo modificado: Crear copia nueva / Sobrescribir en Drive*.
   * Checkbox: *Copiar enlace al portapapeles al abrir*.
   * Checkbox: *Mover archivo local a la Papelera tras subirlo*.
4. **Sistema, Extensiones y Navegador:**
   * Detector automático de navegadores y perfiles Chromium (Chrome, Edge, Brave leyendo `%LOCALAPPDATA%\<Vendor>\<Browser>\User Data\Local State`) + *Predeterminado del sistema*.
   * Checkboxes: *Iniciar con Windows*, *Agregar al menú contextual (clic derecho)*, *Agregar a "Enviar a" (Windows 11)*, y botón *Configurar como programa predeterminado (abre Configuración de Windows)*.
   * Checkboxes de extensiones: `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`, `.csv`, `.ods`, `.odt`, `.odp`, `.rtf`.
   * Mantenimiento: *Limpiar historial local*, *Abrir carpeta de datos y logs*, *Restablecer y desinstalar integración con Windows*.

---

## 10. Plan de Implementación por Hitos

* **Hito 1 (Esqueleto Wails v3, IPC y System Tray Nativo):** Inicialización con `wails3 init`, detección temprana de `os.Args`, servidor/cliente *Named Pipe* con `ACK`, *Mutex* global, `app.SystemTray.New()` nativo y ventana de configuración con creación diferida + hook `WindowClosing`.
* **Hito 2 (OAuth2 y Motor Google Drive):** Flujo loopback local, manejo de `invalid_grant`, SQLite en modo `WAL`, SHA-256, `singleflight` para carpetas por fecha, subida multipart/resumable y *fallback* de conversión.
* **Hito 3 (Integración Windows y Notificaciones):** Registro `HKCU`, acceso directo `SendTo`, `AUMID` + servicio de notificaciones Wails v3, envío a Papelera (`SHFileOperationW`) y escáner de perfiles Chromium.
* **Hito 4 (Frontend 4 Pestañas, Bindings y Empaquetado):** Generación de bindings (`wails3 generate bindings`), UI HTML/CSS/JS limpia de 4 pestañas, rutina `--uninstall` y compilación final en binario único `Go2Drive.exe` mediante `Taskfile.yml`.