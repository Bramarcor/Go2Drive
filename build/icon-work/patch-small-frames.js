// Reemplaza los frames chicos (16 y 20 px) del .ico generado por Wails por
// renders nativos de una variante con trazos más gruesos y sin sombra.
//
// Por qué: Windows elige el frame del System Tray según el DPI (16 @100%,
// 20 @125%), y a ese tamaño la sombra suave y los trazos finos del arte
// principal se convierten en una mancha gris.
//
// Uso:
//   node patch-small-frames.js [icono.ico] [tray-small.svg]
//
// Es idempotente: se puede correr las veces que sea sobre el mismo .ico.
const fs = require("fs");
const path = require("path");
const { Resvg } = require("@resvg/resvg-js");

const SMALL_SIZES = [20, 16];
const PNG_MAGIC = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function fail(msg) {
  console.error(`patch-small-frames: ${msg}`);
  process.exit(1);
}

function renderPng(svg, size) {
  const resvg = new Resvg(svg, {
    fitTo: { mode: "width", value: size },
    background: "rgba(0,0,0,0)",
  });
  return resvg.render().asPng();
}

const icoPath = path.resolve(process.argv[2] || path.join(__dirname, "..", "windows", "icon.ico"));
const svgPath = path.resolve(process.argv[3] || path.join(__dirname, "tray-small.svg"));

const ico = fs.readFileSync(icoPath);
if (ico.length < 6 || ico.readUInt16LE(0) !== 0 || ico.readUInt16LE(2) !== 1) {
  fail(`${icoPath} no es un .ico válido`);
}

const count = ico.readUInt16LE(4);
if (ico.length < 6 + count * 16) {
  fail("cabecera del .ico truncada");
}

const frames = [];
for (let i = 0; i < count; i++) {
  const base = 6 + i * 16;
  const width = ico[base] || 256;
  const height = ico[base + 1] || 256;
  const size = ico.readUInt32LE(base + 8);
  const offset = ico.readUInt32LE(base + 12);
  if (offset + size > ico.length) {
    fail(`frame ${width}x${height} apunta fuera del archivo`);
  }
  frames.push({ width, height, data: ico.subarray(offset, offset + size) });
}

const svg = fs.readFileSync(svgPath);
for (const target of SMALL_SIZES) {
  const frame = frames.find((f) => f.width === target && f.height === target);
  if (!frame) {
    fail(`el .ico no tiene un frame de ${target}x${target}; revisá -sizes en el Taskfile`);
  }
  const png = renderPng(svg, target);
  if (!png.subarray(0, 8).equals(PNG_MAGIC)) {
    fail(`el render de ${target}px no produjo un PNG`);
  }
  frame.data = png;
}

// Reconstruye el .ico con los payloads actualizados.
const header = Buffer.alloc(6 + frames.length * 16);
header.writeUInt16LE(0, 0);
header.writeUInt16LE(1, 2);
header.writeUInt16LE(frames.length, 4);

let offset = header.length;
const payloads = [];
frames.forEach((frame, i) => {
  const base = 6 + i * 16;
  header[base] = frame.width === 256 ? 0 : frame.width;
  header[base + 1] = frame.height === 256 ? 0 : frame.height;
  header[base + 2] = 0; // colores de paleta
  header[base + 3] = 0; // reservado
  header.writeUInt16LE(1, base + 4); // planos
  header.writeUInt16LE(32, base + 6); // bits por píxel
  header.writeUInt32LE(frame.data.length, base + 8);
  header.writeUInt32LE(offset, base + 12);
  offset += frame.data.length;
  payloads.push(frame.data);
});

fs.writeFileSync(icoPath, Buffer.concat([header, ...payloads]));
console.log(
  `patch-small-frames: ${path.basename(icoPath)} -> frames ${SMALL_SIZES.join("/")} desde ${path.basename(svgPath)}`
);
