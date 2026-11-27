# icon-work

Rasteriza el SVG de origen al PNG que consume el pipeline de Wails y ajusta a
mano los frames chicos del `.ico`. No forma parte del build: no se embebe ni se
empaqueta.

## Pipeline

```
"Imagen para Iconos.svg"        (raíz del repo, fuente de verdad)
        │  node render.js
        ▼
build/appicon.png               (1024×1024 RGBA, fondo transparente)
        │  wails3 generate icons
        ▼
build/windows/icon.ico          (256,128,64,48,40,32,24,20,16)
build/darwin/icons.icns
        │  node patch-small-frames.js   ← re-renderiza 16/20 desde tray-small.svg
        ▼
        │  wails3 generate syso  →  go build
        ▼
bin/Go2Drive.exe                (recurso del .exe, taskbar, tray y notificaciones)
```

`build/windows/icon.ico` es el único archivo que se embebe (`//go:embed` en
`main.go`), así que el mismo ICO alimenta el recurso del ejecutable, el System
Tray y las notificaciones toast (AUMID).

## Por qué hay un SVG aparte

Windows elige el frame del System Tray según el DPI: **16 px @100 %**, 20 @125 %,
24 @150 %, 32 @200 %. A 16/20 px la sombra suave del arte principal se convierte
en un halo gris y los trazos finos desaparecen.

`tray-small.svg` es el mismo arte sin sombra y con trazos más gruesos.
`patch-small-frames.js` reemplaza **solo** los frames de 16 y 20 px del ICO
generado por Wails; el resto queda tal cual. Es idempotente.

## Regenerar

```powershell
# Solo si cambió el SVG. La primera vez instala resvg (node_modules/ está ignorado por git).
npm install
node render.js "..\..\Imagen para Iconos.svg" "..\appicon.png" 1024

# Desde la raíz del repo: ICO + ICNS + ajuste de frames chicos
wails3 task common:generate:icons
```

`render.js` acepta cualquier tamaño como tercer argumento; sirve para revisar
cómo se lee el arte a 16/24/32 px antes de generar el ICO.

`make-ico.js` hace lo mismo pero construye un `.ico` completo desde un SVG; se
usa para los íconos de tipo de archivo (ver `build/filetype-icons/README.md`):

```powershell
wails3 task common:generate:filetype-icons
```

## Copias del SVG en la UI

El mismo arte se usa en dos pantallas y **no** se genera automáticamente: son
copias exactas del SVG de origen. Si cambiás el diseño, actualizalas también.

| Archivo | Dónde se ve |
|---|---|
| `frontend/public/appicon.svg` | marca de la barra lateral y favicon de la ventana de configuración |
| `internal/auth/assets/logo.svg` | logo inline de la página de resultado del login OAuth (vector, se ve nítido en cualquier DPI) |

```powershell
# Desde la raíz del repo
Copy-Item "Imagen para Iconos.svg" "frontend\public\appicon.svg" -Force
Copy-Item "Imagen para Iconos.svg" "internal\auth\assets\logo.svg" -Force
npm run build --prefix frontend
```
