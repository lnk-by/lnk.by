// Lists UI strings used in code (t("…") calls) that a catalog lacks, and catalog entries no code uses.
//   node scripts/i18n-check.mjs          report
//   node scripts/i18n-check.mjs --sync   also add missing keys to every non-English catalog (value "",
//                                        which falls back to English) and drop unused ones
// English needs entries only for plurals: a key with {count} whose English forms differ (e.g. "{count} links").
import { readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const SRC = new URL("../src/", import.meta.url).pathname;
const LOCALES = join(SRC, "locales");
const sync = process.argv.includes("--sync");

function files(dir) {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) return f === "locales" ? [] : files(p);
    return /\.(tsx?|jsx?)$/.test(f) && !f.endsWith(".d.ts") ? [p] : [];
  });
}

// t("…"), t('…') or t(`…`) (no ${}) as the first argument
const CALL = /(?<![\w.$])t\(\s*("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|`(?:[^`\\$]|\\.)*`)/g;
const unquote = (lit) => {
  if (lit[0] === '"') return JSON.parse(lit);
  const body = lit.slice(1, -1).replace(/\\(.)/g, (_, c) => ({ n: "\n", t: "\t" })[c] ?? c);
  return body;
};

const used = new Map(); // key -> first file
const dynamic = [];
for (const f of files(SRC)) {
  const src = readFileSync(f, "utf8");
  for (const m of src.matchAll(CALL)) {
    const k = unquote(m[1]);
    if (!used.has(k)) used.set(k, f.slice(SRC.length));
  }
  for (const m of src.matchAll(/(?<![\w.$])(?<!function )t\(\s*(?!["'`)])/g)) {
    const line = src.slice(0, m.index).split("\n").length;
    dynamic.push(`${f.slice(SRC.length)}:${line}`);
  }
}

let problems = 0;
const en = JSON.parse(readFileSync(join(LOCALES, "en.json"), "utf8"));
for (const k of used.keys()) {
  if (/\{count\}/.test(k) && !(k in en)) {
    console.log(`en: plural key without English forms: ${JSON.stringify(k)}  (${used.get(k)})`);
  }
}
for (const f of readdirSync(LOCALES).filter((f) => f.endsWith(".json") && f !== "en.json")) {
  const p = join(LOCALES, f);
  const cat = JSON.parse(readFileSync(p, "utf8"));
  const missing = [...used.keys()].filter((k) => !(k in cat));
  const empty = [...used.keys()].filter((k) => cat[k] === "");
  const unused = Object.keys(cat).filter((k) => !used.has(k));
  console.log(`${f}: ${used.size} keys, ${missing.length} missing, ${empty.length} untranslated, ${unused.length} unused`);
  if (!sync) {
    missing.slice(0, 20).forEach((k) => console.log(`  missing: ${JSON.stringify(k)}  (${used.get(k)})`));
    if (missing.length > 20) console.log(`  … ${missing.length - 20} more`);
    unused.slice(0, 20).forEach((k) => console.log(`  unused: ${JSON.stringify(k)}`));
  }
  problems += missing.length + unused.length;
  if (sync) {
    const out = {};
    for (const k of [...used.keys()].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)) /* code-point order, stable diffs */) out[k] = k in cat ? cat[k] : "";
    writeFileSync(p, JSON.stringify(out, null, 2) + "\n");
  }
}
if (dynamic.length) console.log(`t() with a non-literal first argument (not checked): ${dynamic.length}\n  ${dynamic.slice(0, 10).join("\n  ")}`);
process.exit(problems && !sync ? 1 : 0);
