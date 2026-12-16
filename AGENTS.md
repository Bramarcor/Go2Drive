# AGENTS.md — Instrucciones de Desarrollo para Go2Drive (Wails v3)

Este documento define las reglas arquitectónicas, convenciones de código y restricciones técnicas obligatorias para cualquier agente de IA que trabaje en este repositorio. Leé `SPEC.md` completo antes de implementar cualquier módulo.

## 1. Arquitectura y Estructura de Carpetas Obligatoria

Respetá estrictamente esta separación de responsabilidades para mantener desacoplado el disparador CLI, el núcleo de negocio, las APIs nativas de Windows y los servicios de Wails v3.

**Niveles de documentación:** `docs/` es el sitio público para usuario final (sin jerga técnica ni detalles de implementación); `README.md` es la entrada para desarrolladores; `SPEC.md`, `AGENTS.md`, `CONTRIBUTING.md`, `RELEASING.md`, `UPDATES.md` y `PRIVACY.md` concentran el detalle técnico y las reglas para agentes. Mantené cada cambio en su nivel y no dupliques detalle técnico en el sitio ni en el README.

```
go2drive/
├── main.go                     # Punto de entrada: delega el parseo temprano de os.Args a internal/cli
├── Taskfile.yml                # Pipeline oficial (Task + wails3); incluye build/Taskfile.yml por plataforma
├── build/                      # Assets y Taskfiles de empaquetado (config.yml, windows/, darwin/, linux/, ...)
├── cmd/
│   └── release-tool/           # Genera stable.json, stable.json.sig y SHA256SUMS.txt en el release
├── internal/
│   ├── auth/                   # OAuth2 loopback, token.json, refresh e invalid_grant
│   ├── browser/                # Escáner de perfiles Local State (Chrome/Edge/Brave) y apertura URL
│   ├── cli/                    # Parseo de os.Args: archivo, --minimized, --uninstall, --version, --self-test y salida temprana
│   ├── config/                 # Carga/guardado atómico de config.json, rutas %LOCALAPPDATA%\Go2Drive y logger rotativo
│   ├── db/                     # SQLite (modernc.org/sqlite), migraciones y consultas WAL
│   ├── drive/                  # Cliente Google Drive, SHA-256, singleflight y subidas
│   ├── fileicons/              # Iconos .ico por familia (Word/Excel/PowerPoint/genérico)
│   ├── ipc/                    # Servidor y cliente Named Pipe (\\.\pipe\Go2DrivePipe) + ACK
│   ├── notify/                 # Notificaciones Toast vía servicio oficial de Wails v3 + AUMID
│   ├── processor/              # Cola FIFO, worker pool (max 3), filtros y reintentos de bloqueo
│   ├── release/                # Generación/firma de assets de release (stable.json, Ed25519) y chequeos de versión
│   ├── tray/                   # System Tray nativo de Wails v3 y menú dinámico
│   ├── ui/                     # Servicio Go expuesto al frontend vía application.NewService(...)
│   ├── update/                 # Feed firmado, estado y chequeo de actualizaciones (diseño en UPDATES.md)
│   ├── version/                # Versión canónica de la aplicación (0.2.1)
│   └── win32/                  # Mutex, Registro HKCU, SendTo, Papelera (SHFileOperationW), AUMID, portapapeles
├── docs/                       # Sitio GitHub Pages para usuario final (inicio, guía de uso, descarga, privacidad)
├── release-notes/              # Notas de cada versión (cuerpo del Release y campo notes de stable.json)
├── PRIVACY.md                  # Política de privacidad canónica
├── README.md                   # Puerta de entrada para desarrolladores; el detalle vive en SPEC/CONTRIBUTING/AGENTS
└── frontend/                   # Vite + TypeScript vanilla (sin framework de UI)
    ├── bindings/               # Código generado automáticamente por `wails3 generate bindings`
    ├── index.html
    ├── public/                 # Assets estáticos (imágenes, fuentes, CSS base)
    ├── src/                    # main.ts y style.css
    └── dist/                   # Build de Vite embebido en el binario con go:embed
```

## 2. Reglas Críticas de Implementación (No Negociables)

### 2.1. Arranque Rápido en `main.go`
* **NUNCA** inicialices `application.New(...)`, SQLite ni el System Tray antes de verificar `os.Args`.
* El parseo de argumentos vive en `internal/cli` (`cli.ParseArgs` / `cli.HandleEarlyExit`); `main.go` solo lo invoca antes de tocar cualquier componente de Wails v3.
* Si `os.Args[1]` es una ruta de archivo, `cli.HandleEarlyExit` ejecuta `ipc.SendFileAndWaitAck(path)` y el proceso termina con `os.Exit(0)` sin inicializar Wails.
* El `ACK` del *Named Pipe* solo debe enviarse desde el *daemon* **después** de haber abierto o copiado el archivo fuente, protegiendo adjuntos temporales de Outlook/Teams/WhatsApp.
* El *Named Pipe* se crea con `winio.PipeConfig{SecurityDescriptor: ipc.PipeSecurityDescriptor}` (usuario propietario, Administradores y SYSTEM) y rechaza clientes remotos. No lo cambies por el ACL por defecto: el nombre `\\.\pipe\Go2DrivePipe` es público y cualquier cuenta local podría inyectar rutas o cerrar el daemon.

### 2.2. Patrones Obligatorios de Wails v3 (`github.com/wailsapp/wails/v3`)
* **Usá el System Tray nativo de Wails v3:** Implementá el icono de bandeja usando `app.SystemTray.New()` y `app.Menu.New()`. **NO uses `fyne.io/systray`** ni implementes ventanas Win32 manuales (`HWND_MESSAGE`) para el tray.
* **Prevención de cierre de ventana (`WindowClosing`):** En Wails v3 no existe `HideWindowOnClose` como opción booleana directa; registrá siempre un hook sobre la ventana de configuración:
  ```go
  window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
      window.Hide()
      e.Cancel()
  })
  ```
* **Servicios desacoplados:** Exponé métodos al frontend a través del servicio de `internal/ui/` (struct `ui.Service`), registrándolo con `application.NewService(...)` dentro de `application.Options{ Services: [...] }`. No metas lógica de negocio en `main.go`.
* **Eventos en tiempo real hacia la UI:** Usá `app.Event.Emit("history:updated", ...)` o `app.Event.Emit("auth:changed", ...)` para actualizar la interfaz sin polling innecesario.

### 2.3. Concurrencia y Bases de Datos
* **Uso de `singleflight` en carpetas de Drive:** Toda función que busque o cree subcarpetas en Google Drive debe estar envuelta en `singleflight.Group` para evitar crear carpetas duplicadas cuando entran múltiples archivos simultáneamente.
* **SQLite concurrente:** Configurá siempre `PRAGMA journal_mode=WAL;`, `PRAGMA synchronous=NORMAL;` y `PRAGMA busy_timeout=5000;`. Usá un único pool `*sql.DB` compartido con `SetMaxOpenConns(1)` para escrituras serializadas seguras.

### 2.4. Restricciones de Windows 10/11
* **No intentes escribir en `UserChoice` del Registro:** Windows bloquea modificaciones programáticas a las asociaciones predeterminadas. Implementá `HKCU\Software\RegisteredApplications` y abrí `ms-settings:defaultapps?registeredAppUser=Go2Drive` cuando el usuario solicite configurar el doble clic.
* **Registro `AUMID`:** Asegurate de que `HKCU\Software\Classes\AppUserModelId\Go2Drive.App` esté registrado al arrancar el *daemon* para que las notificaciones de Windows muestren el nombre e icono de **Go2Drive**.
* **Sin elevación UAC:** Jamás escribas en `HKEY_LOCAL_MACHINE` ni en `C:\Program Files`. Todo debe operar bajo `HKCU` y `%LOCALAPPDATA%\Go2Drive\`.

### 2.5. Calidad de Código en Go
* **Compilación pura sin CGO:** El proyecto debe compilar con `CGO_ENABLED=0 GOOS=windows GOARCH=amd64`. No agregues dependencias que requieran GCC.
* **Manejo explícito de errores:** No ignores errores con `_` en operaciones de red, archivos o registro. Logueá todos los errores con contexto en `%LOCALAPPDATA%\Go2Drive\app.log`.
* **Escritura atómica de archivos:** Al guardar `config.json` o `token.json`, escribí primero a un archivo `.tmp` en el mismo directorio y luego renombrá (`os.Rename`) para evitar corrupción ante cortes de energía o cierres abruptos.

### 2.6. Versión y Release
* La versión canónica vive en `internal/version/version.go` (hoy `0.2.1`) y se registra en `app.log` al arrancar el daemon.
* Al cambiarla, actualizá también `build/config.yml`, `frontend/package.json`, `frontend/package-lock.json`, `build/windows/info.json`, `build/windows/wails.exe.manifest`, los metadatos MSIX/NSIS (`build/windows/nsis/wails_tools.nsh`), `build/android/app/build.gradle` (`versionCode` se incrementa manualmente) y los archivos de plataforma que correspondan; después validá con `wails3 task version:check`.
* Cada release nueva requiere `release-notes/vX.Y.Z.md` y se valida localmente con `wails3 task release:prepare VERSION=X.Y.Z`; el tag `vX.Y.Z` dispara `.github/workflows/release.yml` (ver [`RELEASING.md`](RELEASING.md)).
* Sitio público en GitHub Pages desde `docs/` (`main` → `/docs`): <https://bramarcor.github.io/Go2Drive/>. La política de privacidad canónica está en `PRIVACY.md` y debe mantenerse sincronizada con `docs/privacy.html`.
* Los binarios se publican **sin firma Authenticode** (no hay paso de firma de código en el workflow); la integridad se protege con `SHA256SUMS.txt`/`stable.json` y la firma Ed25519 de `stable.json`.
* No edites la versión solo en el README: el release debe quedar coherente en todos los metadatos.
* Para un binario distribuible usá `wails3 task build` con `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET` en `.env` o en el entorno; no uses un `go build -H windowsgui` a secas.
* El pipeline de release (`version:check`, `release:prepare`, `cmd/release-tool`, `.github/workflows/release.yml`) firma `stable.json` con Ed25519. El asset público es `go2drive-windows-amd64.exe`; el manifest usa URL absoluta al tag y `publishedAt` = hora UTC del workflow. El workflow deja un Draft Release que el mantenedor publica manualmente; no reutilices versiones publicadas.
* El proceso completo de publicación (GitHub Releases, `release:prepare`, tag `vX.Y.Z`, Draft manual) está en [`RELEASING.md`](RELEASING.md).

### 2.7. Actualizaciones (Hitos 2-4 implementados; binarios sin firma Authenticode)
* El mecanismo es el updater nativo de Wails v3 (`app.Updater`, paquete `pkg/updater`). **No** agregues un updater propio, un `.exe` auxiliar ni un instalador silencioso como mecanismo de actualización.
* **Invariante de arranque:** `updater.HandleHelperMode()` debe ejecutarse en `main.go` **antes** de `cli.HandleEarlyExit` y del mutex de instancia única. El helper se re-ejecuta mientras el daemon padre sigue vivo; si llega al mutex, sale como instancia duplicada y el swap nunca ocurre.
* La app se actualiza reemplazando el `.exe` en su ruta actual. No cambies la ruta de instalación ni agregues pasos de registro: las asociaciones HKCU apuntan a `os.Executable()`.
* El feed (`stable.json` + `stable.json.sig`) vive fuera del binario, se firma con Ed25519 y se verifica con la clave pública embebida. La clave privada nunca se commitea.
* `internal/update.Manager` orquesta estado/eventos/ticker y `ui.Service` delega; `app.Updater.Init` usa `CheckInterval: 0` y `WindowNone` porque el ticker propio (20 s inicial, 6 h) debe poder apagarse en caliente con `auto_check_updates`. El chequeo automático **solo consulta y avisa, no descarga**; la descarga la inicia el usuario.
* `Queue.Busy()` cuenta workers activos + trabajos en cola; `InstallUpdate(false)` devuelve `update.ErrQueueBusy` y la UI pide confirmación antes de reiniciar. El skip y el “toast una vez por versión” se persisten en `update-state.json`; el chequeo manual limpia el skip. El canal se mantiene fijo en `stable`.
* No cambies `version.Version`, `update.DefaultFeedURL` ni `update.publicKeyBase64` de `var` a `const`: se inyectan con `-ldflags -X` en builds de prueba. El E2E local se ejecuta con `wails3 task release:e2e`.
* Detalle completo, decisiones del Hito 3, formato del manifest y pipeline de release: [`UPDATES.md`](UPDATES.md).

## 3. Comandos de Verificación y Flujo de Trabajo del Agente

1. **Verificación de compilación y bindings sin bloquear terminal:**
   * **NUNCA** ejecutes `wails3 dev` ni lances `go2drive.exe` en modo *daemon* desde tu herramienta de terminal, ya que quedará corriendo en segundo plano y bloqueará la sesión.
   * Validá siempre tus cambios ejecutando:
     ```bash
     wails3 generate bindings
     go vet ./...
     go test ./...
     CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/go2drive.exe .
     ```
   * Un build con `-H windowsgui` a secas **no** sirve para repartir: queda con `REPLACE_WITH_CLIENT_ID` y el login devuelve `Error 401: invalid_client`. Para un binario distribuible usá `wails3 task build` con `GO2DRIVE_CLIENT_ID` y `GO2DRIVE_CLIENT_SECRET` exportadas (ver `README.md`, sección **Compilar desde el código**); `internal/auth.StartLoginFlow` falla con `ErrMissingCredentials` en vez de abrir el navegador cuando faltan.
   * En Windows, si `wails3 task build` muestra `uname`/`tail` not found y devuelve exit code 1 aunque el `.exe` se haya generado, agregá `C:\Program Files\Git\usr\bin` al `PATH` y reintentá.
2. **Desarrollo incremental:**
   * Implementá y testeá un paquete de `internal/` a la vez antes de conectarlo a `internal/ui/` y `frontend/`.
   * Escribí tests unitarios (`*_test.go`) para: cálculo SHA-256 y caché SQLite, conversión de MIME types, escaneo de perfiles `Local State`, cola concurrente y deduplicación de carpetas con `singleflight`.
3. **Frontend minimalista:**
   * Mantené `frontend/` como Vite + TypeScript vanilla (sin frameworks de UI): `src/main.ts` y `src/style.css` con variables CSS y soporte claro/oscuro, importando los bindings generados desde `frontend/bindings/`.
   * Assets estáticos en `frontend/public/`; el build de Vite (`frontend/dist/`) es lo que se embebe en el binario, así que corré `npm run build` (o `wails3 task build`) después de tocar el frontend.