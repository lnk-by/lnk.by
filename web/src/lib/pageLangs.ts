// Polyglot landing pages, editor side. A page lists its languages in config.languages (default first);
// a text value for language L is stored next to the default one as "<key>@L", inside list items too.
// An empty translation shows the default text. The server bakes one file per language
// (shared/service/landingpage/languages.go).
import type { PageConfig, TemplateField } from "../api/types";

// Languages offered for pages: those the server has a native name for (keep in sync with nativeNames there).
export const PAGE_LANGS = [
  "am", "ar", "az", "be", "bg", "bn", "ca", "cs", "da", "de", "el", "en", "es", "et", "fa", "fi", "fr", "ga", "he", "hi", "hr", "hu",
  "hy", "id", "it", "ja", "ka", "kk", "ko", "lt", "lv", "ms", "nl", "no", "pl", "pt", "ro", "ru", "sk", "sl", "sr", "sv", "th", "tr",
  "uk", "ur", "uz", "vi", "yi", "zh",
];

type Item = Record<string, unknown>;

// The editing user's own languages among PAGE_LANGS, best first: the UI language (ui), then the
// browser's (Accept-Language) — offered first, the way the app's own language switch does.
export function myLanguages(ui: string, browser: readonly string[] = navigator.languages?.length ? navigator.languages : [navigator.language]): string[] {
  const out: string[] = [];
  const tags = [ui, ...browser];
  for (const tag of tags) {
    let c = (tag || "").toLowerCase().split("-")[0];
    if (c === "iw") c = "he";
    if (c === "nb" || c === "nn") c = "no";
    if (PAGE_LANGS.includes(c) && !out.includes(c)) out.push(c);
  }
  return out;
}

export function pageLanguages(config: PageConfig): string[] {
  const list = Array.isArray(config.languages) ? (config.languages as unknown[]).filter((l): l is string => typeof l === "string" && l !== "") : [];
  if (list.length) return list;
  return [typeof config.language === "string" && config.language ? config.language : "en"];
}

// Text a visitor reads: translated per language. Request headers are technical, not shown.
// A brochure's PDF ("document") is per language too: one PDF for each.
export const translatable = (f: TemplateField) => (f.type === "text" || f.type === "textarea" || f.type === "document") && f.key !== "headers";

export const langKey = (key: string, lang: string, def: string) => (lang === def ? key : `${key}@${lang}`);

const str = (v: unknown) => (typeof v === "string" ? v : "");

// The translatable keys of a page: top-level fields, and per list field its items' fields (a visit
// card's contacts: their labels).
function textKeys(fields: TemplateField[]) {
  const top = fields.filter(translatable).map((f) => f.key);
  const lists = fields
    .filter((f) => f.type === "list" || f.type === "channels")
    .map((f) => ({ key: f.key, item: f.type === "channels" ? ["label"] : (f.item ?? []).filter(translatable).map((x) => x.key) }));
  return { top, lists };
}

const arr = (v: unknown) => (Array.isArray(v) ? (v as Item[]) : []);

// A menu's category groups and their categories: objects with a translatable name. usedOnly: just the
// categories some dish has, and their groups (the others never show on the page).
function catObjects(config: PageConfig, fields: TemplateField[], usedOnly = false): Item[] {
  const used = new Set<unknown>();
  if (usedOnly) for (const it of arr(config.items)) for (const id of Array.isArray(it.categories) ? it.categories : []) used.add(id);
  const out: Item[] = [];
  for (const f of fields) {
    if (f.type !== "categoryGroups") continue;
    for (const g of arr(config[f.key])) {
      const cats = arr(g.categories).filter((c) => !usedOnly || used.has(c.id));
      if (cats.length || !usedOnly) out.push(g, ...cats);
    }
  }
  return out;
}

function eachText(config: PageConfig, fields: TemplateField[], fn: (obj: Item, key: string) => void, usedOnly = false) {
  const { top, lists } = textKeys(fields);
  for (const k of top) fn(config, k);
  for (const l of lists) for (const it of (config[l.key] as Item[] | undefined) ?? []) for (const k of l.item) fn(it, k);
  for (const c of catObjects(config, fields, usedOnly)) fn(c, "name");
}

// How many texts lang still lacks: the default has words, the translation is empty. A value without
// letters (a price, a number) reads the same in every language.
export function missingCount(config: PageConfig, fields: TemplateField[], lang: string): number {
  let n = 0;
  eachText(
    config,
    fields,
    (obj, k) => {
      if (/\p{L}/u.test(str(obj[k])) && !str(obj[`${k}@${lang}`]).trim()) n++;
    },
    true, // a menu category no dish has never shows: nothing to translate yet
  );
  return n;
}

function clone(config: PageConfig, fields: TemplateField[]): PageConfig {
  const next: PageConfig = { ...config };
  for (const f of fields) {
    if ((f.type === "list" || f.type === "channels") && Array.isArray(next[f.key])) next[f.key] = (next[f.key] as Item[]).map((it) => ({ ...it }));
    if (f.type === "categoryGroups" && Array.isArray(next[f.key])) next[f.key] = arr(next[f.key]).map((g) => ({ ...g, categories: arr(g.categories).map((c) => ({ ...c })) }));
  }
  return next;
}

export function addLanguage(config: PageConfig, lang: string): PageConfig {
  const langs = pageLanguages(config);
  return langs.includes(lang) ? config : { ...config, languages: [...langs, lang] };
}

// Drops a language and its translations.
export function removeLanguage(config: PageConfig, fields: TemplateField[], lang: string): PageConfig {
  const next = clone(config, fields);
  next.languages = pageLanguages(config).filter((l) => l !== lang);
  const strip = (obj: Item) => {
    for (const k of Object.keys(obj)) if (k.endsWith(`@${lang}`)) delete obj[k];
  };
  strip(next);
  for (const f of fields) if (f.type === "list" || f.type === "channels") for (const it of (next[f.key] as Item[] | undefined) ?? []) strip(it);
  for (const c of catObjects(next, fields)) strip(c);
  return next;
}

// Makes lang the default: its texts move to the plain keys and the old default's texts to "@old".
// Where lang had no translation, the old text simply stays the default (still untranslated in lang).
export function makeDefault(config: PageConfig, fields: TemplateField[], lang: string): PageConfig {
  const langs = pageLanguages(config);
  const old = langs[0];
  if (lang === old || !langs.includes(lang)) return config;
  const next = clone(config, fields);
  next.languages = [lang, ...langs.filter((l) => l !== lang)];
  eachText(next, fields, (obj, k) => {
    const mine = str(obj[`${k}@${lang}`]);
    const theirs = str(obj[k]);
    if (mine.trim()) {
      if (theirs.trim()) obj[`${k}@${old}`] = theirs;
      obj[k] = mine;
    }
    delete obj[`${k}@${lang}`];
  });
  return next;
}

// Changes the language of a one-language page (its texts stay; only the label and direction change).
export function setOnlyLanguage(config: PageConfig, lang: string): PageConfig {
  const next: PageConfig = { ...config, languages: [lang] };
  delete next.language;
  return next;
}

// Copies another page's texts into this page as its lang translation: for each text field, the other
// page's text in lang if it has one (as its default or a translation), else its default text. List
// items pair up by position. Only texts are copied: pictures, links, phone numbers, e-mails and colors
// stay this page's own. Returns the new config, how many texts were copied, how many already-entered
// translations they replace, and how many of the other page's list items had no counterpart here.
export function copyTexts(config: PageConfig, fields: TemplateField[], lang: string, other: PageConfig) {
  const otherDef = pageLanguages(other)[0];
  const pick = (obj: Item, k: string) => (otherDef === lang ? str(obj[k]) : str(obj[`${k}@${lang}`]).trim() ? str(obj[`${k}@${lang}`]) : str(obj[k]));
  const next = clone(config, fields);
  let copied = 0;
  let replaced = 0;
  let unmatched = 0;
  const put = (to: Item, from: Item, k: string) => {
    const v = pick(from, k);
    if (!v.trim()) return;
    const key = `${k}@${lang}`;
    if (str(to[key]).trim() && str(to[key]) !== v) replaced++;
    to[key] = v;
    copied++;
  };
  const { top, lists } = textKeys(fields);
  for (const k of top) put(next, other, k);
  for (const l of lists) {
    const mine = (next[l.key] as Item[] | undefined) ?? [];
    const theirs = Array.isArray(other[l.key]) ? (other[l.key] as Item[]) : [];
    theirs.forEach((it, i) => {
      if (i >= mine.length) unmatched++;
      else for (const k of l.item) put(mine[i], it, k);
    });
  }
  // menu categories pair up by id (pages made from the same starter share them)
  const theirCats = new Map(catObjects(other, fields).map((c) => [c.id, c]));
  for (const c of catObjects(next, fields)) {
    const o = theirCats.get(c.id);
    if (o) put(c, o, "name");
  }
  return { config: next, copied, replaced, unmatched };
}
