// Generates web/src/assets/world.svg — a low-res world map with one <path id="XX"> per country
// (ISO alpha-2), for the analytics choropleth. Source: Natural Earth 110m Admin-0 countries
// (public domain). Regenerate:
//   curl -sSL -o /tmp/ne110m.geojson \
//     https://raw.githubusercontent.com/nvkelso/natural-earth-vector/master/geojson/ne_110m_admin_0_countries.geojson
//   node web/scripts/gen-world-svg.mjs /tmp/ne110m.geojson
import { readFileSync, writeFileSync } from "node:fs";

const src = process.argv[2];
const W = 1000, H = 500; // equirectangular, 2:1
const gj = JSON.parse(readFileSync(src, "utf8"));

const px = (lon) => +(((lon + 180) * W) / 360).toFixed(1);
const py = (lat) => +(((90 - lat) * H) / 180).toFixed(1);
const ring = (r) => "M" + r.map(([lon, lat]) => `${px(lon)} ${py(lat)}`).join("L") + "Z";
const polys = (geom) => {
  const list = geom.type === "Polygon" ? [geom.coordinates] : geom.type === "MultiPolygon" ? geom.coordinates : [];
  return list.map((poly) => poly.map(ring).join("")).join("");
};
const code = (p) => {
  const eh = p.ISO_A2_EH, a2 = p.ISO_A2;
  if (/^[A-Z]{2}$/.test(eh)) return eh;
  if (/^[A-Z]{2}$/.test(a2)) return a2;
  return null;
};

const byCode = new Map();
const names = new Map();
for (const f of gj.features) {
  const c = code(f.properties);
  if (!c) continue;
  byCode.set(c, (byCode.get(c) ?? "") + polys(f.geometry));
  if (!names.has(c)) names.set(c, f.properties.NAME || c);
}

const paths = [...byCode.entries()]
  .sort((a, b) => a[0].localeCompare(b[0]))
  .map(([c, d]) => `<path id="${c}" d="${d}"/>`)
  .join("\n");

const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${W} ${H}" width="100%" preserveAspectRatio="xMidYMid meet">\n${paths}\n</svg>\n`;
writeFileSync("web/src/assets/world.svg", svg);
console.log(`wrote web/src/assets/world.svg — ${byCode.size} countries, ${(svg.length / 1024).toFixed(0)}KB`);
