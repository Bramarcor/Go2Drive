# Íconos por tipo de archivo

SVGs de origen de los íconos que identifican cada familia. La app los usa como
`DefaultIcon` del ProgID de cada tipo, así que en el Explorador y en "Abrir con"
se ven de distinto color según el archivo.

## Mapeo actual

| SVG | Familia | Extensiones | ProgID | Color |
|---|---|---|---|---|
| `docx.svg` | Word | `.docx`, `.doc` | `Go2Drive.Document.Word` | Azul `#1B5EBE` |
| `xlsx.svg` | Excel | `.xlsx`, `.xls`, `.csv` | `Go2Drive.Document.Excel` | Verde `#107C41` |
| `pptx.svg` | PowerPoint | `.pptx`, `.ppt` | `Go2Drive.Document.PowerPoint` | Rojo `#D24726` |
| `Generic.svg` | Genérico | `.ods`, `.odt`, `.odp`, `.rtf` y todo lo demás | `Go2Drive.Document` | Gris `#64748B` |

`.csv` va con Excel porque es la aplicación que el usuario espera para abrirlo.

## Requisitos si los rediseñás

- **SVG** cuadrado, `viewBox="0 0 512 512"`, fondo transparente, sin texto con
  fuente (si lleva texto, convertilo a curvas).
- Legible a **16 px**: es el tamaño real en las listas del Explorador.
- Contenido dentro del 80 % central, con margen transparente.
- No hacen falta `.ico` ni tamaños: se generan desde el SVG.

## Generación

```powershell
# Desde la raíz del repo
wails3 task common:generate:filetype-icons
```

Eso escribe `internal/fileicons/assets/{docx,xlsx,pptx,generic}.ico` con 9
frames (256, 128, 64, 48, 40, 32, 24, 20, 16), renderizados al tamaño exacto
desde cada SVG por `build/icon-work/make-ico.js`.

Los `.ico` se commitean: el binario los embebe con `go:embed` y no depende del
renderizador en tiempo de build. El task corre solo cuando cambia algún SVG.

## Dónde termina todo

Al arrancar, la app escribe los cuatro `.ico` en
`%LOCALAPPDATA%\Go2Drive\icons\` (solo si el contenido cambió) y registra en
`HKCU\Software\Classes`:

- un ProgID por familia con su `DefaultIcon` y `shell\open\command`;
- `HKCU\Software\Go2Drive\Capabilities\FileAssociations` con la extensión → ProgID;
- `OpenWithProgids` por extensión;
- y dispara `SHChangeNotify` para que Explorer repinte.
