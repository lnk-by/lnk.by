// UI translation. The English text is the key (gettext style): t() looks the text up in the current
// language's catalog (web/src/locales/<lang>.json) and falls back to the English text, so a partly
// translated catalog still works. Placeholders are {name}. A catalog value can be an object of CLDR plural
// forms ({ one, few, many, other, … }), picked by vars.count with Intl.PluralRules.
//
// The language is module state: setLanguage() loads the catalog, sets <html lang dir>, saves the choice and
// notifies subscribers; App re-mounts its tree on change, so every t() — in components or plain functions —
// re-renders. Never call t() at module scope: a module constant is evaluated once, in the start-up language.

export type Dir = "ltr" | "rtl";
export interface Language {
  code: string; // BCP 47 primary tag
  native: string; // the language's name in itself
  english: string;
  dir: Dir;
}

// The UI languages. Adding one = an entry here + web/src/locales/<code>.json (+ the check script).
export const LANGUAGES: Language[] = [
  { code: "en", native: "English", english: "English", dir: "ltr" },
  { code: "he", native: "עברית", english: "Hebrew", dir: "rtl" },
  { code: "ru", native: "Русский", english: "Russian", dir: "ltr" },
];

type PluralForms = Partial<Record<Intl.LDMLPluralRule, string>>;
type Catalog = Record<string, string | PluralForms>;

// Lazy catalogs: each language is its own chunk, loaded when chosen.
const loaders = import.meta.glob<Catalog>("../locales/*.json", { import: "default" });

const KEY = "lnkby.lang";
const DEFAULT = "en";

let lang = DEFAULT;
let catalog: Catalog = {};
let english: Catalog = {}; // English plural forms
let plural = new Intl.PluralRules(DEFAULT);
const listeners = new Set<() => void>();

export const language = () => lang;
export const languageInfo = (code = lang) => LANGUAGES.find((l) => l.code === code) ?? LANGUAGES[0];
export const dir = (): Dir => languageInfo().dir;
const supported = (code: string) => LANGUAGES.some((l) => l.code === code);

// The user's system languages (the browser's Accept-Language list) that the UI supports, best first.
export function systemLanguages(): string[] {
  const out: string[] = [];
  for (const tag of navigator.languages?.length ? navigator.languages : [navigator.language]) {
    const code = (tag || "").toLowerCase().split("-")[0];
    const c = code === "iw" ? "he" : code; // legacy Hebrew tag
    if (supported(c) && !out.includes(c)) out.push(c);
  }
  return out;
}

function initial(): string {
  const saved = localStorage.getItem(KEY);
  if (saved && supported(saved)) return saved;
  return systemLanguages()[0] ?? DEFAULT;
}

async function load(code: string): Promise<Catalog> {
  const f = loaders[`../locales/${code}.json`];
  return f ? await f() : {};
}

function apply(code: string, cat: Catalog) {
  lang = code;
  catalog = cat;
  plural = new Intl.PluralRules(code);
  const root = document.documentElement;
  root.lang = code;
  root.dir = languageInfo(code).dir;
}

// Load the start-up language before the first render.
export async function initI18n(): Promise<void> {
  english = await load("en");
  const code = initial();
  apply(code, code === "en" ? english : await load(code).catch(() => ({})));
}

export async function setLanguage(code: string): Promise<void> {
  if (!supported(code) || code === lang) return;
  const cat = code === "en" ? english : await load(code);
  localStorage.setItem(KEY, code);
  apply(code, cat);
  listeners.forEach((l) => l());
}

export function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export type Vars = Record<string, string | number>;

function fill(s: string, vars?: Vars): string {
  if (!vars) return s;
  return s.replace(/\{(\w+)\}/g, (m, k: string) => {
    const v = vars[k];
    if (v === undefined) return m;
    if (typeof v === "number") return fmtNum(v);
    // In a right-to-left language, isolate each inserted value (FSI…PDI, as Fluent does) so a
    // left-to-right value — a date range, e-mail, URL, Latin name — keeps its own order and doesn't
    // reorder the sentence around it. The marks are invisible.
    return languageInfo().dir === "rtl" ? `\u2068${v}\u2069` : v;
  });
}

function pick(forms: PluralForms, count: number, rules: Intl.PluralRules): string | undefined {
  return forms[rules.select(count)] ?? forms.other;
}

const enRules = new Intl.PluralRules("en");

// Translate. `text` is the English source; it is also the lookup key.
export function t(text: string, vars?: Vars): string {
  const v = catalog[text];
  const count = typeof vars?.count === "number" ? vars.count : undefined;
  if (typeof v === "string" && v) return fill(v, vars);
  if (v && typeof v === "object" && count !== undefined) {
    const s = pick(v, count, plural);
    if (s) return fill(s, vars);
  }
  // fall back to English (with its plural forms, if any)
  const e = english[text];
  if (e && typeof e === "object" && count !== undefined) {
    const s = pick(e, count, enRules);
    if (s) return fill(s, vars);
  }
  return fill(text, vars);
}

// Locale-aware formatting in the UI language.
export function fmtNum(n: number, opts?: Intl.NumberFormatOptions): string {
  return n.toLocaleString(lang, opts);
}
export function fmtDate(d: Date | string | number, opts?: Intl.DateTimeFormatOptions): string {
  const date = d instanceof Date ? d : new Date(d);
  return date.toLocaleDateString(lang, opts);
}
export function fmtDateTime(d: Date | string | number, opts?: Intl.DateTimeFormatOptions): string {
  const date = d instanceof Date ? d : new Date(d);
  return date.toLocaleString(lang, opts);
}
// "in 3 days" / "2 hours ago" in the UI language, in the largest whole unit (minutes up to months).
export function fmtRelative(d: Date | string | number, now = Date.now()): string {
  const ms = (d instanceof Date ? d : new Date(d)).getTime() - now;
  const units: [Intl.RelativeTimeFormatUnit, number][] = [
    ["month", 30 * 86400e3],
    ["day", 86400e3],
    ["hour", 3600e3],
    ["minute", 60e3],
  ];
  const rtf = new Intl.RelativeTimeFormat(lang, { numeric: "auto" });
  for (const [unit, size] of units) {
    if (Math.abs(ms) >= size) return rtf.format(Math.round(ms / size), unit);
  }
  return rtf.format(0, "minute");
}

// Names of regions and languages in the UI language (Intl.DisplayNames), cached per language.
const displayNames = new Map<string, Intl.DisplayNames | null>();
export function displayName(type: "region" | "language", code: string): string | undefined {
  const k = `${lang}:${type}`;
  if (!displayNames.has(k)) {
    displayNames.set(k, typeof Intl !== "undefined" && "DisplayNames" in Intl ? new Intl.DisplayNames([lang], { type }) : null);
  }
  try {
    return displayNames.get(k)?.of(code);
  } catch {
    return undefined;
  }
}
