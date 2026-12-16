# Go2Drive

**Abrí un `.docx` desde el Explorador y abrilo en Google Docs, sin subirlo a mano.**

Go2Drive es una aplicación residente para **Windows 10/11 (x64)** que intercepta documentos ofimáticos locales, los sube a una carpeta organizada de **Google Drive** y los abre en el navegador como **Google Docs, Sheets o Slides**. Vive en la bandeja del sistema, no abre ventanas en el uso diario y no requiere permisos de administrador.

Un solo ejecutable portable (`go2drive.exe`, ~26 MB), escrito en **Go + Wails v3**, con datos aislados por usuario en `%LOCALAPPDATA%\Go2Drive\`.

> **Versión 0.2.1**
> Sitio y descargas: <https://bramarcor.github.io/Go2Drive/> · Descarga directa: [`go2drive-windows-amd64.exe`](https://github.com/Bramarcor/Go2Drive/releases/latest/download/go2drive-windows-amd64.exe)
> Guía para usuarios: <https://bramarcor.github.io/Go2Drive/guia.html> · Privacidad: <https://bramarcor.github.io/Go2Drive/privacy.html>

## Formatos soportados

**Activos por defecto:** `.docx`, `.doc`, `.xlsx`, `.xls`, `.pptx`, `.ppt`.

**Opcionales** (Configuración → Sistema → Extensiones habilitadas): `.csv`, `.ods`, `.odt`, `.odp`, `.rtf`.

Con la conversión a formato Google activa: `.docx`, `.doc`, `.odt` y `.rtf` van a Docs; `.xlsx`, `.xls`, `.csv` y `.ods` a Sheets; `.pptx`, `.ppt` y `.odp` a Slides. Sin conversión se suben en su formato original. En total se soportan 11 extensiones.

## Qué es y cómo funciona

1. Abrís un documento local desde el Explorador, el menú contextual, "Enviar a", arrastrándolo sobre el `.exe` o desde la línea de comandos.
2. El mismo `.exe` arranca en modo disparador, envía la ruta al daemon por un Named Pipe y termina en milisegundos.
3. El daemon abre el archivo, responde el `ACK`, calcula su SHA-256 y consulta la caché local en SQLite.
4. Si el archivo es nuevo o cambió, lo sube a Drive (cola FIFO con hasta 3 workers); si no cambió, abre la copia existente sin volver a subirlo.
5. El navegador abre el documento con el perfil elegido y, opcionalmente, se copia el enlace o se manda el original a la Papelera de Windows.

**Modo archivo único:** mantiene un solo documento en `<carpeta raíz>/<subcarpeta>`, envía el anterior a la papelera de Google Drive y omite historial y deduplicación. Solo permite una subida a la vez.

## Descargar y usar

Para el uso diario alcanza con descargar el `.exe` desde el sitio o desde [GitHub Releases](https://github.com/Bramarcor/Go2Drive/releases/latest) y ejecutarlo: crea `%LOCALAPPDATA%\Go2Drive\`, registra la integración con Windows y abre el navegador para vincular la cuenta de Google. El detalle paso a paso está en la [Guía de uso](https://bramarcor.github.io/Go2Drive/guia.html).

Guardalo en una carpeta fija y escribible (`Documentos\Go2Drive`, `%LOCALAPPDATA%\Programs\Go2Drive\`, etc.): la integración de Windows y el updater apuntan a la ruta actual del `.exe`. Si lo movés, ejecutalo una vez desde la nueva ubicación; si lo borrás, hacelo después de `--uninstall`.

### Formas de abrir un documento

| Camino | Cómo |
| --- | --- |
| Menú contextual | Clic derecho → **Abrir con Go2Drive** |
| "Enviar a" | Clic derecho → **Enviar a** → **Abrir con Go2Drive** |
| Arrastrar | Soltar el archivo sobre `go2drive.exe` |
| Línea de comandos | `.\bin\go2drive.exe "C:\ruta\documento.docx"` |
| Programa predeterminado | Doble clic (requiere confirmar la asociación en Windows) |

### Bandeja del sistema

- Clic en el icono / **Abrir configuración**: abre o enfoca la configuración.
- **Actualizar** (solo visible si hay una versión nueva): abre la tarjeta de actualizaciones.
- **Últimos archivos**: los 5 documentos recientes; abre su enlace en Drive.
- **Pausar interceptación**: suspende el procesamiento (no persiste al reiniciar).
- **Salir**: cierra pipe, cola, SQLite y el proceso.

### CLI

```powershell
.\bin\go2drive.exe                    # daemon (abre login si no hay sesión)
.\bin\go2drive.exe --minimized        # daemon silencioso
.\bin\go2drive.exe "C:\ruta\doc.docx" # disparador
.\bin\go2drive.exe --uninstall        # quitar integración de Windows
.\bin\go2drive.exe --version          # muestra la versión y sale
.\bin\go2drive.exe --self-test        # autodiagnóstico aislado sin UI
```

`--uninstall` pide confirmación para borrar `%LOCALAPPDATA%\Go2Drive`; no borra archivos de Drive ni el `.exe`. `--version` y `--self-test` no inicializan Wails ni el daemon, y `--self-test` trabaja en un directorio temporal.

## Configuración

Todos los ajustes se editan desde la ventana de configuración de la app (se guardan solos ~300 ms después del último cambio) y se persisten en `%LOCALAPPDATA%\Go2Drive\config.json` con escritura atómica.

La referencia completa de claves, valores por defecto y descripción está en [`SPEC.md` §6.2](SPEC.md#62-esquema-configjson).

## Datos locales

| Archivo | Contenido |
| --- | --- |
| `config.json` | Preferencias. |
| `history.db` (+ `-wal`, `-shm`) | Historial y caché anti-duplicados. |
| `token.json` | Token OAuth y email. **No compartir.** |
| `update-state.json` | Versión omitida y avisos de actualización. |
| `app.log` (+ `.1`, `.2`) | Log rotativo de 5 MB con 2 respaldos. |
| `crash.log` | Pánicos de runtime. |
| `app.ico` / `icons\` | Iconos de la app y por tipo de archivo. |

Para empezar de cero: **Limpiar historial** desde la configuración, o cerrar la app, borrar la carpeta y volver a vincular la cuenta.

## Solución de problemas

| Síntoma | Causa / solución |
| --- | --- |
| `401 invalid_client` | Build sin credenciales. Compilá con `GO2DRIVE_CLIENT_ID`/`SECRET` o cargá las `custom_*` en `config.json`. |
| `403 access_denied` | App OAuth en Testing y usuario no agregado, o app externa sin publicar. |
| No aparece "Abrir con Go2Drive" | Extensión deshabilitada o caché del Explorador. Guardá la config y reiniciá Explorer. |
| El disparador no hace nada | Daemon caído o pipe ocupado. Revisá `app.log`; el disparador intenta levantar el daemon. |
| La sesión expiró | Token revocado o vencido. Borrá `token.json` y relanzá el login. |
| No sube un archivo | Extensión deshabilitada, 0 bytes, temporal (`~$*`, `.part`) o bloqueado por antivirus. |
| Se duplica al reabrir un archivo | Comportamiento por defecto. Activá **Sobrescribir**. |
| En modo único se ignora un archivo | Ya hay otra subida en curso. Esperá y volvé a abrirlo. |
| No aparecen los toasts | Notificaciones de Windows o "No molestar" desactivados. |
| No se ofrece una actualización | Se omitió esa versión ("Más tarde") o se desactivó el chequeo automático; usá **Buscar actualizaciones** en la tarjeta **Actualizaciones**. |
| La ventana está en blanco | Falta `frontend/dist` o falló Vite. Recompilá y revisá `app.log`. |
| Quedó una instancia colgada | Tray → **Salir**, `--uninstall` o Administrador de tareas. |

## Limitaciones y próximos pasos

- Solo Windows 10/11 x64, una cuenta de Google a la vez, cola en memoria, sin vigilancia de carpetas, sin historial en la UI, UI solo en español.
- Los binarios se publican **sin firma Authenticode**: SmartScreen o Smart App Control pueden advertir. La integridad se verifica con `SHA256SUMS.txt` y el manifest de actualizaciones firmado con Ed25519.
- Próximos pasos: persistir la cola, múltiples cuentas, vigilancia de carpetas, historial en la UI e i18n.

## Compilar desde el código

### Requisitos

| Herramienta | Versión |
| --- | --- |
| Go | 1.26+ (`go.mod` fija `1.26.0` y `toolchain go1.27.5`) |
| Wails CLI | `v3.1.0` (`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`) |
| Node.js / npm | Node 20.19+ o 22.12+ (Vite 8) |
| `makensis` | Opcional, solo para instalador NSIS |

Las versiones exactas de dependencias viven en `go.mod` y `frontend/package.json`.

### Build

Go2Drive usa un cliente **OAuth Desktop app** con el scope `https://www.googleapis.com/auth/drive.file`. Creá el tuyo en Google Cloud Console y pegá las credenciales en un `.env` en la raíz (ignorado por Git):

```ini
GO2DRIVE_CLIENT_ID=1234567890-abcdef.apps.googleusercontent.com
GO2DRIVE_CLIENT_SECRET=GOCSPX-xxxxxxxxxxxxxxxx
```

```powershell
git clone <URL-DEL-REPOSITORIO> go2drive
cd go2drive
go mod download
npm --prefix frontend ci
wails3 generate bindings
wails3 task build                # produce bin\go2drive.exe con las credenciales embebidas
```

- `wails3 task build` instala dependencias, genera bindings y compila el frontend automáticamente. Sin credenciales el login falla con `ErrMissingCredentials` / `401 invalid_client`.
- Variantes: `wails3 task build DEV=true` (desarrollo), `wails3 task build ARCH=arm64` (ARM64), `wails3 task run` (ejecutar el binario compilado), `wails3 dev` (hot-reload, queda en primer plano).
- Un `go build` directo sirve para comprobar que compila, pero no embebe credenciales y requiere `frontend/dist/` ya construido.
- No ejecutes `wails3 dev` ni dejes el daemon corriendo mientras reemplazás el `.exe`: se bloquea el archivo.

Los pasos completos de Google Cloud, el instalador NSIS/MSIX, la firma y el proceso de release están en los documentos de abajo.

Verificación mínima antes de commitear: `wails3 generate bindings`, `go vet ./...`, `go test ./...` (y el `go build` de control). La lista obligatoria y las convenciones están en [`CONTRIBUTING.md`](CONTRIBUTING.md) y [`AGENTS.md`](AGENTS.md).

## Documentación

| Archivo | Contenido |
| --- | --- |
| [`docs/`](docs/) | Sitio público para usuarios: inicio, guía de uso, descarga y privacidad. |
| [`SPEC.md`](SPEC.md) | Especificación funcional y técnica: arranque, cola, SQLite, registro, IPC, config y builds. |
| [`CONTRIBUTING.md`](CONTRIBUTING.md) | Cómo contribuir: entorno, credenciales de Google, verificación, tests y convenciones. |
| [`AGENTS.md`](AGENTS.md) | Reglas de arquitectura e implementación para agentes de IA y mantenedores. |
| [`RELEASING.md`](RELEASING.md) | Publicación de versiones, distribución del binario, instalador y firma. |
| [`UPDATES.md`](UPDATES.md) | Diseño del sistema de actualizaciones (feed firmado, swap in-place). |
| [`PRIVACY.md`](PRIVACY.md) | Política de privacidad canónica (sincronizada con `docs/privacy.html`). |

Reportá bugs en [GitHub Issues](https://github.com/Bramarcor/Go2Drive/issues) con la versión de Go2Drive, la versión de Windows y el extracto relevante de `app.log`.

## Créditos y licencia

Desarrollado con asistencia de IA: Antigravity, Claude Code y OpenCode.

[Licencia MIT](LICENSE) © 2026 Bramarcor.
