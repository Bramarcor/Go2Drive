# Política de privacidad de Go2Drive

Versión web: <https://bramarcor.github.io/Go2Drive/privacy.html>

Go2Drive es una aplicación local para Windows: no tiene servidor propio, no incluye telemetría
ni analítica, y solo se comunica por red con los servicios necesarios para cumplir la acción que
vos solicitás.

## Datos que se envían por red

### Google Drive (cuenta de Google del usuario)

- Solo cuando abrís un documento local con Go2Drive, la aplicación lo sube a tu propia cuenta de
  Google Drive mediante la API oficial de Google Drive v3.
- El permiso OAuth solicitado es `drive.file`: acceso únicamente a los archivos que crea o abre
  la propia aplicación. Go2Drive no lee ni modifica el resto de tu Drive.
- El inicio de sesión se completa en el navegador con el flujo OAuth 2.0 de Google, usando un
  servidor local de loopback (`127.0.0.1`) en tu equipo. La contraseña de Google nunca pasa por
  Go2Drive.
- Las subidas, búsquedas de carpetas y aperturas de documentos ocurren solo por acción del
  usuario o del enlace que el usuario abre.

### GitHub Releases (actualizaciones)

- Si la búsqueda automática de actualizaciones está activa, o cuando pulsás **Buscar
  actualizaciones**, la aplicación descarga `stable.json` y `stable.json.sig` desde
  `https://github.com/Bramarcor/Go2Drive/releases/latest/download/`.
- Un ejecutable nuevo solo se descarga cuando vos iniciás la descarga desde la UI. El updater
  verifica la firma Ed25519 del manifest y el SHA-256 del binario antes de usarlo.
- No se envía información tuya en esas solicitudes; como en cualquier descarga HTTP, GitHub
  recibe los metadatos normales de conexión (dirección IP, user-agent).

## Datos almacenados localmente

Todos los datos de Go2Drive viven en `%LOCALAPPDATA%\Go2Drive\` y no salen de tu equipo:

| Archivo | Contenido |
| --- | --- |
| `config.json` | Preferencias de la aplicación. |
| `history.db` (+ `-wal`, `-shm`) | Historial de archivos subidos y caché anti-duplicados por SHA-256. |
| `token.json` | Token OAuth y dirección de la cuenta de Google vinculada. **No compartir.** |
| `update-state.json` | Último chequeo, versión omitida y versión preparada para actualizar. |
| `app.log` + respaldos, `crash.log` | Logs locales de diagnóstico. No se envían automáticamente. |
| `app.ico`, `icons\` | Iconos de la aplicación y por tipo de archivo. |

## Uso de información de Google (Limited Use)

El uso y la transferencia a cualquier otra aplicación de información recibida de las API de
Google por parte de Go2Drive cumplirá con la
[Google API Services User Data Policy](https://developers.google.com/terms/api-services-user-data-policy),
incluidos los requisitos de uso limitado (*Limited Use*). En particular:

- La información de Google solo se usa para subir los archivos que el usuario elige y abrir
  enlaces de documentos.
- No se vende ni se transfiere a terceros, salvo lo necesario para proveer la funcionalidad
  solicitada por el usuario.
- No se usa para publicidad ni para entrenar modelos de lenguaje.
- Ninguna persona lee esos datos, salvo con el consentimiento del usuario o por obligación legal.

## Sin rastreo de terceros

- Sin telemetría, analítica, crash reporting automático ni identificadores publicitarios.
- Sin publicidad ni venta de datos.
- Sin envío de información a servidores del mantenedor (no existe tal servidor).

## Cómo borrar tus datos

- En la aplicación: **Configuración → Sistema → Restablecer integración** permite borrar los
  datos locales y la integración con Windows.
- Revocá el acceso de Go2Drive desde <https://myaccount.google.com/permissions>.
- Cerrado el daemon, borrá la carpeta `%LOCALAPPDATA%\Go2Drive\`. Los documentos ya subidos a tu
  Google Drive se administran desde Google Drive.

## Contacto

Para consultas sobre privacidad, abrí un issue en
<https://github.com/Bramarcor/Go2Drive/issues>.

Última actualización: 15 de diciembre de 2026.
