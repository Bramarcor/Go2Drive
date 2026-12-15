# Firma de código con SignPath Foundation

> **Estado:** formulario enviado a SignPath Foundation el 2026-12-15; respuesta pendiente por email.
> Integración preparada y **apagada hasta que aprueben**.
> Pendientes al aprobar: ver [`UPDATES.md`](../UPDATES.md) §13 → «PENDIENTE al aprobar SignPath».

Mientras no estén cargados los secretos `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID`,
el workflow `.github/workflows/release.yml` compila y publica exactamente como antes (sin firma).
Si se carga solo uno de los dos, el workflow falla para evitar publicar sin firma por descuido.

## Archivos

| Archivo | Qué es |
| --- | --- |
| `artifact-configuration.xml` | Artifact Configuration de SignPath: firma `go2drive.exe` con Authenticode y exige `product-name="Go2Drive"`, `product-version="${version}"` y `company-name="Bramarcor"`. Cargarla en el proyecto SignPath (o pegarla en el editor de la UI) con slug `go2drive-release` (o definir la variable `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG`). |

## Cómo se comporta el workflow

| Configuración en GitHub | Resultado |
| --- | --- |
| Sin `SIGNPATH_API_TOKEN` / `SIGNPATH_ORGANIZATION_ID` | Igual que antes: build y release **sin firmar**. |
| Ambos cargados | Sube `bin/go2drive.exe` con `actions/upload-artifact` (`archive: false`), envía la solicitud a SignPath (`release-signing`), espera la aprobación manual (hasta 1 h), descarga el `.exe` firmado en `dist/signed/`, verifica `Get-AuthenticodeSignature` (`Valid`, firmante **SignPath Foundation**, timestamp RFC 3161) y el `--version`, y recién entonces copia el binario firmado a `dist/release/` y genera `SHA256SUMS.txt`, `stable.json` y `stable.json.sig`. |
| Solo uno de los dos | Falla con error explícito. |

## Activación (una vez aprobados)

1. Instalar la [SignPath GitHub App](https://github.com/apps/signpath) en el repositorio si SignPath lo indica (el conector `GitHub.com` debe estar vinculado al proyecto).
2. En SignPath:
   - proyecto con slug `go2drive` (si es otro, definir la variable `SIGNPATH_PROJECT_SLUG`),
   - signing policy `release-signing` con aprobación manual (si tiene otro slug, definir `SIGNPATH_SIGNING_POLICY_SLUG`),
   - cargar `artifact-configuration.xml` con slug `go2drive-release` (o definir `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG`, o dejarla como Artifact Configuration default vaciando la variable),
   - crear un usuario CI con rol *Submitter* sobre la policy y un API token,
   - anotar el Organization ID (GUID).
3. En GitHub → Settings → Secrets and variables → Actions:
   - secret `SIGNPATH_API_TOKEN`: token del usuario CI;
   - secret (o variable) `SIGNPATH_ORGANIZATION_ID`: Organization ID.
   - Opcionales (variables): `SIGNPATH_PROJECT_SLUG`, `SIGNPATH_SIGNING_POLICY_SLUG`, `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG`.
4. Probar con una versión nueva: tag `vX.Y.Z` → workflow → aprobar la solicitud en SignPath (llega por email y queda linkeada en el run) dentro de la hora → verificar el Draft y el `.exe`:
   - `Get-AuthenticodeSignature .\go2drive-windows-amd64.exe` → `Status: Valid`, firmante SignPath Foundation, `TimeStamperCertificate` presente;
   - `Get-FileHash` coincide con `SHA256SUMS.txt` y `stable.json` (el hash es del binario **ya firmado**);
   - descarga manual y auto-update en Windows 11 con **Smart App Control** activo.
5. Actualizar el estado de "pendiente de aprobación" a "firmado por SignPath Foundation" en `README.md`, `docs/*.html`, `CODE_SIGNING.md`, `SPEC.md`, `UPDATES.md`, `AGENTS.md` y las notas de la release.

## Cómo desactivarla

Basta con borrar `SIGNPATH_API_TOKEN` y `SIGNPATH_ORGANIZATION_ID` de GitHub: el workflow vuelve a publicar sin firmar (las notas deben indicarlo). Para quitarla por completo, borrar `.signpath/`, los pasos marcados como SignPath en `release.yml` y las referencias en la documentación.
