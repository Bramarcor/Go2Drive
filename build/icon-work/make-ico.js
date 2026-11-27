// Construye un .ico multirresolución a partir de un SVG, renderizando cada frame
// al tamaño exacto (sin reescalar un PNG grande).
//
// Uso:
//   node make-ico.js <input.svg> <output.ico> [256,128,64,...]
const fs = require("fs");
const path = require("path");
const { Resvg } = require("@resvg/resvg-js");

const DEFAULT_SIZES = [256, 128, 64, 48, 40, 32, 24, 20, 16];
const PNG_MAGIC = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function fail(msg) {
  console.error(`make-ico: ${msg}`);
  process.exit(1);
}

const [, , input, output, sizesArg] = process.argv;
if (!input || !output) {
  fail("uso: node make-ico.js <input.svg> <output.ico> [tamaños]");
}
const sizes = sizesArg
  ? sizesArg.split(",").map((s) => parseInt(s.trim(), 10))
  : DEFAULT_SIZES;
for (const size of sizes) {
  if (!Number.isInteger(size) || size < 1 || size > 256) {
    fail(`tamaño inválido: ${size} (1-256)`);
  }
}

const svg = fs.readFileSync(path.resolve(input));
const frames = sizes.map((size) => {
  const resvg = new Resvg(svg, {
    fitTo: { mode: "width", value: size },
    background: "rgba(0,0,0,0)",
  });
  const png = resvg.render().asPng();
  if (!png.subarray(0, 8).equals(PNG_MAGIC)) {
    fail(`el render de ${size}px no produjo un PNG`);
  }
  return { size, data: png };
});

const header = Buffer.alloc(6 + frames.length * 16);
header.writeUInt16LE(0, 0); // reservado
header.writeUInt16LE(1, 2); // tipo: icono
header.writeUInt16LE(frames.length, 4);

let offset = header.length;
const payloads = [];
frames.forEach((frame, i) => {
  const base = 6 + i * 16;
  header[base] = frame.size === 256 ? 0 : frame.size;
  header[base + 1] = frame.size === 256 ? 0 : frame.size;
  header[base + 2] = 0; // colores de paleta
  header[base + 3] = 0; // reservado
  header.writeUInt16LE(1, base + 4); // planos
  header.writeUInt16LE(32, base + 6); // bits por píxel
  header.writeUInt32LE(frame.data.length, base + 8);
  header.writeUInt32LE(offset, base + 12);
  offset += frame.data.length;
  payloads.push(frame.data);
});

fs.mkdirSync(path.dirname(path.resolve(output)), { recursive: true });
fs.writeFileSync(path.resolve(output), Buffer.concat([header, ...payloads]));
console.log(
  `${output} -> ${sizes.length} frames (${sizes.join(", ")}) desde ${path.basename(input)}`
);
