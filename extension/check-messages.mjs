// Checks the extension's message catalogs: every key used in the code exists in English, and every
// language has the same keys as English with the same $1… placeholders. Run by `make extension`.
import { readFileSync, readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const dir = dirname(fileURLToPath(import.meta.url));
const load = (lang) => JSON.parse(readFileSync(join(dir, "_locales", lang, "messages.json"), "utf8"));
const en = load("en");
let errors = 0;
const fail = (m) => (errors++, console.error(m));

const files = ["manifest.json", ...readdirSync(dir).filter((f) => /\.(js|html)$/.test(f)), ...readdirSync(join(dir, "content")).map((f) => join("content", f))];
const used = new Set();
for (const f of files) {
  const src = readFileSync(join(dir, f), "utf8");
  for (const re of [/__MSG_(\w+)__/g, /\b(?:msg|t)\("(\w+)"/g, /getMessage\("(\w+)"/g, /data-i18n(?:-\w+)?="(\w+)"/g]) for (const m of src.matchAll(re)) if (!m[1].startsWith("@@")) used.add(m[1]);
}
for (const k of used) if (!en[k]) fail(`en: missing "${k}" (used in the code)`);
for (const k of Object.keys(en)) if (!used.has(k)) fail(`en: "${k}" is not used`);

const holes = (s) => (s.match(/\$\d/g) || []).sort().join(",");
for (const lang of readdirSync(join(dir, "_locales"))) {
  if (lang === "en") continue;
  const cat = load(lang);
  for (const k of Object.keys(en)) {
    if (!cat[k]?.message) fail(`${lang}: missing "${k}"`);
    else if (holes(cat[k].message) !== holes(en[k].message)) fail(`${lang}: "${k}" has placeholders ${holes(cat[k].message) || "none"}, English has ${holes(en[k].message) || "none"}`);
  }
  for (const k of Object.keys(cat)) if (!en[k]) fail(`${lang}: "${k}" is not in English`);
}
if (errors) process.exit(1);
console.log(`messages OK: ${Object.keys(en).length} keys, ${readdirSync(join(dir, "_locales")).length} languages`);
