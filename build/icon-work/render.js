// Rasteriza un SVG cuadrado a PNG con fondo transparente.
//
// Uso:
//   node render.js <input.svg> <output.png> <tamaño>
//
// Ejemplo (desde build/icon-work):
//   node render.js "../../Imagen para Iconos.svg" "../appicon.png" 1024
const fs = require("fs");
const path = require("path");
const { Resvg } = require("@resvg/resvg-js");

const [, , input, output, sizeArg] = process.argv;
if (!input || !output) {
  console.error("Uso: node render.js <input.svg> <output.png> [tamaño=1024]");
  process.exit(1);
}

const size = parseInt(sizeArg || "1024", 10);
if (!Number.isInteger(size) || size < 1 || size > 8192) {
  console.error(`Tamaño inválido: ${sizeArg}`);
  process.exit(1);
}

const svg = fs.readFileSync(path.resolve(input));
const resvg = new Resvg(svg, {
  fitTo: { mode: "width", value: size },
  background: "rgba(0,0,0,0)",
});
const png = resvg.render().asPng();
fs.writeFileSync(path.resolve(output), png);
console.log(`${output} -> ${size}x${size} (${png.length} bytes)`);
