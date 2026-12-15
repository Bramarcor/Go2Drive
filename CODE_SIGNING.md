# Code signing policy

**Free code signing provided by SignPath.io, certificate by SignPath Foundation.**

Sitios oficiales: [SignPath.io](https://about.signpath.io) · [SignPath Foundation](https://signpath.org).

> **Estado:** alta del proyecto en SignPath Foundation pendiente de aprobación. Las releases
> oficiales se firmarán con Authenticode (y timestamp RFC 3161) cuando la suscripción esté
> activa. Las versiones `v0.2.0` y `v0.2.1` se publicaron sin firma Authenticode.

Versión web: <https://bramarcor.github.io/Go2Drive/code-signing.html>

## Qué se firma

- Solo el ejecutable oficial de release `go2drive-windows-amd64.exe`, compilado desde el código
  fuente de [Bramarcor/Go2Drive](https://github.com/Bramarcor/Go2Drive) en GitHub Actions sobre
  runners `windows-latest` al pushear un tag `vX.Y.Z`.
- La firma Authenticode se aplica en el pipeline **después** de compilar el ejecutable y
  **antes** de calcular `SHA256SUMS.txt`, `stable.json` y `stable.json.sig`. Firmar modifica el
  archivo, por lo que los hashes publicados corresponden al binario ya firmado.
- No se firman builds locales, compilaciones desde forks ni artefactos que no provengan del
  workflow oficial de release.
- Además de Authenticode, el canal de actualizaciones usa una firma Ed25519 sobre `stable.json`,
  verificada por el updater integrado con la clave pública embebida en el binario.

## Equipo y roles

| Rol | Miembro |
| --- | --- |
| **Authors** (committers) | [Bramarcor](https://github.com/Bramarcor) — único mantenedor del repositorio. |
| **Reviewers** | [Bramarcor](https://github.com/Bramarcor) revisa los cambios propuestos por personas externas (pull requests). |
| **Approvers** | [Bramarcor](https://github.com/Bramarcor) aprueba cada solicitud de firma de release en SignPath. |

Go2Drive es un proyecto de mantenedor único; todas las cuentas del equipo tienen autenticación
de dos factores (MFA) activa en GitHub y en SignPath. Cada release requiere aprobación manual de
la solicitud de firma.

## Cómo verificar la firma

En PowerShell, sobre el ejecutable descargado de una release firmada:

```powershell
Get-AuthenticodeSignature .\go2drive-windows-amd64.exe |
    Format-List Status, StatusMessage, SignerCertificate, TimeStamperCertificate
```

- `Status` debe ser `Valid`.
- `SignerCertificate` corresponde a un certificado emitido por una CA pública a **SignPath Foundation**.
- `TimeStamperCertificate` debe estar presente (timestamp RFC 3161), para que la firma siga siendo
  válida tras vencer el certificado.

Integridad adicional del ejecutable y del feed:

```powershell
Get-FileHash .\go2drive-windows-amd64.exe -Algorithm SHA256
Get-Content .\SHA256SUMS.txt
Get-Content .\stable.json
```

El hash calculado debe coincidir con `SHA256SUMS.txt` y con el campo `digest` de `stable.json`.
El updater verifica además la firma Ed25519 de `stable.json` con la clave pública embebida antes
de descargar.

## Privacidad y contacto

El comportamiento en red de Go2Drive está descrito en [`PRIVACY.md`](PRIVACY.md) y en
<https://bramarcor.github.io/Go2Drive/privacy.html>. Para consultas sobre esta política o sobre
la firma de código, abrí un issue en
<https://github.com/Bramarcor/Go2Drive/issues>.
