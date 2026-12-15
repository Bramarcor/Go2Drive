# RELEASING.md — Proceso de release de Go2Drive

> Documento para mantenedores y agentes. Para `v0.1.0`, el código vive en `main` (GitLab) y los binarios en la rama huérfana `releases`. **Plan acordado a partir de `v0.2.0`:** migrar el proyecto a **GitHub público** y publicar binarios + feed del updater en **GitHub Releases** vía **GitHub Actions** y **SignPath Foundation** (ver [`UPDATES.md`](UPDATES.md)).

## 1. Modelo de ramas

| Rama | Contenido |
| --- | --- |
| `main` | Código fuente, documentación, tests y commits de desarrollo. |
| `releases` | Solo binarios compilados, checksums y notas de versión. No tiene relación de historial con `main`. |

Estructura de `releases`:

```text
releases/
├── README.md                 # Tabla de versiones y uso
├── .gitattributes            # *.exe binary
└── v0.1.0/
    ├── go2drive.exe
    ├── SHA256SUMS.txt
    └── RELEASE_NOTES.md
```

La versión actual es `0.1.0`. Cada release nuevo agrega una carpeta `vX.Y.Z/`; no se sobrescriben versiones ya publicadas.

## 2. Preparar la versión en `main`

### 2.1. Sincronizar la versión

Si la versión cambia (por ejemplo de `0.1.0` a `0.2.0`), actualizá todos estos archivos:

- `internal/version/version.go` (fuente canónica)
- `build/config.yml`
- `frontend/package.json` y `frontend/package-lock.json`
- `build/windows/info.json`
- `build/windows/wails.exe.manifest`
- `build/windows/msix/app_manifest.xml` y `template.xml`
- `build/linux/nfpm/fpm.yaml`
- `build/darwin/*.plist` y `build/ios/*.plist`
- `build/android/app/build.gradle` (incluido `versionCode`)
- `README.md`, `SPEC.md`, `AGENTS.md` y `RELEASING.md` si mencionan la versión

Verificá que no queden versiones viejas:

```powershell
git grep -n "0.1.0"
```

Después, commiteá el bump en `main` antes de compilar.

### 2.2. Compilar

```powershell
git switch main
git pull --ff-only

# En Windows, si wails3 task build falla con uname/tail not found:
$env:PATH = "C:\Program Files\Git\usr\bin;$env:PATH"

wails3 task build
```

El resultado es `bin\go2drive.exe`. Confirmá que el build lleva las credenciales OAuth embebidas: el pipeline debe imprimir `Credenciales OAuth embebidas en el binario.`

### 2.3. Verificar

```powershell
go vet ./...
go test ./...

Get-Item .\bin\go2drive.exe | Select-Object Length, LastWriteTime
(Get-FileHash .\bin\go2drive.exe -Algorithm SHA256).Hash.ToLower()
```

Si ejecutás el binario, `%LOCALAPPDATA%\Go2Drive\app.log` debe mostrar `version=X.Y.Z` al arrancar. No dejes el daemon corriendo cuando vayas a reemplazar el `.exe`.

## 3. Publicar el binario en `releases`

Ejecutá estos comandos desde la raíz de `main`. Usá un worktree temporal para no cambiar de rama ni tocar tu copia de trabajo:

```powershell
$version = "0.2.0"
$repo = (Get-Location).Path
$rel = Join-Path $env:TEMP "go2drive-releases"

# Si quedó un worktree anterior, limpialo
git worktree remove --force $rel 2>$null
if (Test-Path $rel) { Remove-Item -Recurse -Force $rel }

# Asegurar que exista la rama local releases (en un clon nuevo solo está origin/releases)
git fetch origin
if (-not (git branch --list releases)) {
    git branch --track releases origin/releases
}

git worktree add $rel releases

$dest = Join-Path $rel "v$version"
New-Item -ItemType Directory -Force $dest | Out-Null
Copy-Item "$repo\bin\go2drive.exe" "$dest\go2drive.exe"

$hash = (Get-FileHash "$dest\go2drive.exe" -Algorithm SHA256).Hash.ToLower()
$size = (Get-Item "$dest\go2drive.exe").Length
"$hash  go2drive.exe" | Set-Content -Encoding ascii "$dest\SHA256SUMS.txt"

"Version: $version"
"Size:    $size"
"SHA256:  $hash"
```

Creá `vX.Y.Z\RELEASE_NOTES.md` con este formato:

```markdown
# Go2Drive vX.Y.Z

- **Fecha:** YYYY-MM-DD
- **Archivo:** go2drive.exe
- **Tamaño:** N bytes
- **SHA-256:** <hash>
- **Plataforma:** Windows 10/11 x64
- **Requisitos:** WebView2 Runtime, internet y una cuenta de Google

## Cambios

- ...

## Nota

El binario no está firmado. SmartScreen puede pedir confirmación.
```

Actualizá también `README.md` de la rama `releases` agregando la fila:

```markdown
| `vX.Y.Z` | YYYY-MM-DD | [go2drive.exe](vX.Y.Z/go2drive.exe) | [SHA-256](vX.Y.Z/SHA256SUMS.txt) |
```

Commit y push:

```powershell
git -C $rel add .
git -C $rel commit -m "release: v$version (binario)"
git -C $rel push

git worktree remove --force $rel
```

## 4. Verificar la publicación

```powershell
git fetch origin
git log --oneline -3 origin/releases
git ls-tree -r --name-only origin/releases | Select-String "v$version"
```

Comprobá que el hash remoto coincida con el local:

```powershell
git show origin/releases:v$version/SHA256SUMS.txt
```

## 5. GitLab Release (opcional)

GitLab **no adjunta binarios directamente** en una Release: las Release solo enlazan assets. Si querés una Release de GitLab, subí el `.exe` al **Generic Package Registry** y enlazalo como asset:

```powershell
$project = "bramarcor%2Fgo2drive"
$version = "0.2.0"
$token = Read-Host "PAT de GitLab con scope api"

curl.exe --fail-with-body --location `
  --header "PRIVATE-TOKEN: $token" `
  --upload-file "bin\go2drive.exe" `
  "https://gitlab.com/api/v4/projects/$project/packages/generic/go2drive/$version/go2drive.exe"
```

Después creá la Release en **Deploy → Releases → New release** y agregá el paquete como asset (`link_type: package`).

Para un proyecto privado, los links directos a assets requieren autenticación. Si necesitás descarga anónima, el proyecto debe ser público o el binario debe estar alojado en un lugar público.

## 6. Reglas para agentes

- **No** commitear `bin/`, `.env`, `token.json`, `frontend/dist` ni `node_modules` en `main`.
- **No** agregar código fuente a `releases`; esa rama contiene solo binarios y metadatos.
- **No** sobrescribir una versión ya publicada. Si hay un error, publicá `X.Y.Z+1`.
- **Siempre** verificar el SHA-256 antes y después de copiar el binario.
- **No** hacer force-push a `releases` salvo pedido explícito del mantenedor.
- Mantener la tabla de versiones ordenada de más nueva a más vieja.
- Para muchas versiones, evaluar Git LFS o el Package Registry: cada `.exe` pesa ~26 MB.

## 7. Problemas comunes

| Síntoma | Solución |
| --- | --- |
| `git worktree add` falla porque el path existe | `git worktree remove --force <path>` y reintentar. |
| El `.exe` está bloqueado | Cerrá el daemon desde el tray y reintentar el build/copia. |
| `git add .` no incluye el `.exe` | Estás en `main`, donde `bin/` está ignorado. Usá el worktree de `releases`. |
| El hash no coincide | Volvé a copiar el binario y recalculá `SHA256SUMS.txt`; no publiques el archivo. |
| Push rechazado en `releases` | `git -C $rel pull --rebase` y volvé a pushear. |
| Release de GitLab sin descarga anónima | Proyecto privado: usá Package Registry con token o hacé público el proyecto. |

## 8. Feed de actualizaciones y transición a GitHub (planificado)

El updater automático todavía no está implementado; el diseño completo, el formato del manifest y el nuevo pipeline con GitHub + SignPath están en [`UPDATES.md`](UPDATES.md). Esta sección resume las reglas vigentes para la transición.

### 8.1. Migración de GitLab privado a GitHub público

`https://gitlab.com/bramarcor/go2drive/-/raw/releases/...` redirige a `/users/sign_in`: un equipo sin credenciales no puede descargar. **Decisión acordada:** migrar el código a un **repositorio público en GitHub**, usar **GitHub Releases** para alojar binarios y el feed firmado (`stable.json` + `stable.json.sig`), y compilar/firmar en **GitHub Actions** (`windows-latest`) con **SignPath Foundation** (firma Authenticode gratuita para Open Source). Una vez operativo GitHub Releases, la rama huérfana `releases` quedará solo como archivo histórico de `v0.1.0`.

### 8.2. Reglas de publicación del feed

- Si se firma el binario con **Authenticode** (requerido para evitar bloqueos de **Smart App Control** en Windows 11 y avisos de SmartScreen al distribuir; ver [`UPDATES.md`](UPDATES.md#54-firma-authenticode-del-binario-windows--smart-app-control)), firmar **cada nuevo `.exe`** inmediatamente después de compilar y **antes** de calcular `SHA256SUMS.txt` y el `digest` de `stable.json`.
- Publicar el release como **draft**; subir el `.exe`, `SHA256SUMS.txt`, `stable.json` y `stable.json.sig`; recién entonces publicar el release.
- El manifest va **último**: nunca debe existir un `stable.json` que apunte a un asset inexistente o con otro hash.
- Firmar `stable.json` con la clave Ed25519 fuera del repositorio (gestor de secretos o variable protegida de CI). La clave privada no se commitea; la pública vive en `internal/update/pubkey.go`.
- No reutilizar una versión ya publicada: si el binario cambió (o se firmó después), publicá `X.Y.Z+1` y actualizá el manifest.
- Verificar que `stable.json` declare la misma versión que `internal/version.Version` y que el `digest` coincida con el SHA-256 del `.exe` subido.
- El binario `0.1.0` no incluye updater: la primera actualización a `0.2.0` se instala manualmente, una sola vez.
