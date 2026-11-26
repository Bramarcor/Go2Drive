# AGENTS.md — Instrucciones de Desarrollo para Go2Drive (Wails v3)

Este documento define las reglas arquitectónicas, convenciones de código y restricciones técnicas obligatorias para cualquier agente de IA que trabaje en este repositorio. Leé `SPEC.md` completo antes de implementar cualquier módulo.

## 1. Arquitectura y Estructura de Carpetas Obligatoria

Respetá estrictamente esta separación de responsabilidades para mantener desacoplado el disparador CLI, el núcleo de negocio, las APIs nativas de Windows y los servicios de Wails v3:

```
go2drive/
├── main.go                     # Punto de entrada: evaluación temprana de os.Args (CLI vs Daemon Wails v3)
├── Taskfile.yml                # Pipeline oficial de build y generación de bindings de Wails v3
├── build/                      # Assets de empaquetado (iconos .ico/.png, manifiesto Windows)
├── internal/
│   ├── config/                 # Carga/guardado atómico de config.json y rutas %LOCALAPPDATA%\Go2Drive
│   ├── db/                     # SQLite (modernc.org/sqlite), migraciones y consultas WAL
│   ├── drive/                  # Cliente Google Drive, OAuth loopback, singleflight y subidas
│   ├── ipc/                    # Servidor y cliente Named Pipe (\\.\pipe\Go2DrivePipe) + ACK
│   ├── processor/              # Cola FIFO, worker pool (max 3), filtros y reintentos de bloqueo
│   ├── services/               # Servicios Go expuestos al frontend vía application.NewService(...)
│   ├── win32/                  # Mutex, Registro HKCU, SendTo, Papelera (SHFileOperationW), AUMID
│   └── browser/                # Escáner de perfiles Local State (Chrome/Edge/Brave) y apertura URL
└── frontend/                   # HTML, CSS y JS/TS limpio (sin frameworks pesados)
    ├── bindings/               # Código generado automáticamente por `wails3 generate bindings`
    ├── index.html
    ├── styles.css
    └── app.js
```

## 2. Reglas Críticas de Implementación (No Negociables)

### 2.1. Arranque Rápido en `main.go`
* **NUNCA** inicialices `application.New(...)`, SQLite ni el System Tray antes de verificar `os.Args`.
* Si `os.Args[1]` es una ruta de archivo, ejecutá `ipc.SendFileAndWaitAck(path)` y terminá con `os.Exit(0)` antes de tocar cualquier componente de Wails v3.
* El `ACK` del *Named Pipe* solo debe enviarse desde el *daemon* **después** de haber abierto o copiado el archivo fuente, protegiendo adjuntos temporales de Outlook/Teams/WhatsApp.

### 2.2. Patrones Obligatorios de Wails v3 (`github.com/wailsapp/wails/v3`)
* **Usá el System Tray nativo de Wails v3:** Implementá el icono de bandeja usando `app.SystemTray.New()` y `app.Menu.New()`. **NO uses `fyne.io/systray`** ni implementes ventanas Win32 manuales (`HWND_MESSAGE`) para el tray.
* **Prevención de cierre de ventana (`WindowClosing`):** En Wails v3 no existe `HideWindowOnClose` como opción booleana directa; registrá siempre un hook sobre la ventana de configuración:
  ```go
  window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
      window.Hide()
      e.Cancel()
  })
  ```
* **Servicios desacoplados:** Exponé métodos al frontend creando structs en `internal/services/` y registrándolos con `application.NewService(...)` dentro de `application.Options{ Services: [...] }`. No metas lógica de negocio en `main.go`.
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

## 3. Comandos de Verificación y Flujo de Trabajo del Agente

1. **Verificación de compilación y bindings sin bloquear terminal:**
   * **NUNCA** ejecutes `wails3 dev` ni lances `Go2Drive.exe` en modo *daemon* desde tu herramienta de terminal, ya que quedará corriendo en segundo plano y bloqueará la sesión.
   * Validá siempre tus cambios ejecutando:
     ```bash
     wails3 generate bindings
     go vet ./...
     go test ./...
     CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o bin/Go2Drive.exe .
     ```
2. **Desarrollo incremental:**
   * Implementá y testeá un paquete de `internal/` a la vez antes de conectarlo a `internal/services/` y `frontend/`.
   * Escribí tests unitarios (`*_test.go`) para: cálculo SHA-256 y caché SQLite, lógica de conversión de MIME types, escaneo de perfiles `Local State` y cola concurrente con `singleflight`.
3. **Frontend minimalista:**
   * Mantené `frontend/` limpio en HTML5, CSS3 moderno (variables CSS con soporte claro/oscuro) y JS/TS importando los bindings generados en `./bindings/`, sin agregar bundlers pesados innecesarios.