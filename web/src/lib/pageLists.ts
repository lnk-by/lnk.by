// The repeating parts of a page — menu dishes, form questions, language-chooser entries, visit-card
// contacts and link-in-bio buttons — edited as lists from the preview and the side panel alike.
// A list is a config array of items, except "links": the link-in-bio buttons are the flat keys
// link1Label/link1Url … link5Label/link5Url, addressed here by slot (0 = link1 … 4 = link5).
import type { PageConfig } from "../api/types";

export type Item = Record<string, unknown>;
export type ListOp = "up" | "down" | "dup" | "remove" | "add" | "move";

export const LINKS = "links";
export const MAX_LINKS = 5;

const str = (v: unknown) => (typeof v === "string" ? v : "");
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T;

// ---- link-in-bio slots ----

// One button: label/url plus the label's translations ("label@<lang>"), and its slot.
export interface LinkRow extends Item {
  slot: number;
  label: string;
  url: string;
}

const linkLabel = (slot: number) => `link${slot + 1}Label`;
const linkUrl = (slot: number) => `link${slot + 1}Url`;

// The used slots (a text or a URL), in order.
export function linkRows(config: PageConfig): LinkRow[] {
  const rows: LinkRow[] = [];
  for (let s = 0; s < MAX_LINKS; s++) {
    const label = str(config[linkLabel(s)]);
    const url = str(config[linkUrl(s)]);
    if (!label.trim() && !url.trim()) continue;
    const row: LinkRow = { slot: s, label, url };
    for (const k of Object.keys(config)) if (k.startsWith(linkLabel(s) + "@")) row["label@" + k.slice(linkLabel(s).length + 1)] = config[k];
    rows.push(row);
  }
  return rows;
}

// Writes the rows back to slots 1..n (compacted), clearing the rest.
function setLinkRows(config: PageConfig, rows: Item[]): PageConfig {
  const next: PageConfig = {};
  for (const [k, v] of Object.entries(config)) if (!/^link[1-5](Label|Url)(@.*)?$/.test(k)) next[k] = v;
  for (let s = 0; s < MAX_LINKS; s++) {
    const r = rows[s];
    next[linkLabel(s)] = r ? str(r.label) : "";
    next[linkUrl(s)] = r ? str(r.url) : "";
    if (r) for (const k of Object.keys(r)) if (k.startsWith("label@")) next[`${linkLabel(s)}@${k.slice(6)}`] = r[k];
  }
  return next;
}

// ---- generic ----

// The items of a list. For "links", rows carry their slot (the index the preview and panel use).
export function listItems(config: PageConfig, list: string): Item[] {
  if (list === LINKS) return linkRows(config);
  const v = config[list];
  return Array.isArray(v) ? (v as Item[]) : [];
}

// Sets one field of item index (key may be a translation, "<field>@<lang>").
export function setItemField(config: PageConfig, list: string, index: number, key: string, value: unknown): PageConfig {
  if (list === LINKS) {
    const [field, lang] = key.split("@");
    const base = field === "url" ? linkUrl(index) : linkLabel(index);
    return { ...config, [lang ? `${base}@${lang}` : base]: value };
  }
  return { ...config, [list]: listItems(config, list).map((it, i) => (i === index ? { ...it, [key]: value } : it)) };
}

// Applies a structural change: move up/down, move to position `to` (drag and drop; the position the
// item ends up at, counted among the list's items), duplicate, remove, or add newItem at the end.
// Returns the new config and the index of the item to focus (the moved, copied or added one).
export function applyListOp(config: PageConfig, list: string, op: ListOp, index: number, newItem: Item = {}, to = -1): { config: PageConfig; focus: number } {
  const links = list === LINKS;
  const items = links ? linkRows(config).map((r) => ({ ...r })) : [...listItems(config, list)];
  // for links, index is a slot: find its position among the used slots
  const pos = links ? items.findIndex((r) => r.slot === index) : index;
  let focus = pos;
  switch (op) {
    case "up":
    case "down": {
      const j = pos + (op === "up" ? -1 : 1);
      if (pos < 0 || j < 0 || j >= items.length) return { config, focus: index };
      [items[pos], items[j]] = [items[j], items[pos]];
      focus = j;
      break;
    }
    case "move": {
      const j = Math.max(0, Math.min(to, items.length - 1));
      if (pos < 0 || to < 0 || j === pos) return { config, focus: index };
      const [it] = items.splice(pos, 1);
      items.splice(j, 0, it);
      focus = j;
      break;
    }
    case "dup":
      if (pos < 0 || (links && items.length >= MAX_LINKS)) return { config, focus: index };
      items.splice(pos + 1, 0, clone(items[pos]));
      focus = pos + 1;
      break;
    case "remove":
      if (pos < 0) return { config, focus: index };
      items.splice(pos, 1);
      focus = Math.min(pos, items.length - 1);
      break;
    case "add":
      if (links && items.length >= MAX_LINKS) return { config, focus: index };
      items.push(newItem);
      focus = items.length - 1;
      break;
  }
  // after a links change the rows are compacted, so a row's slot is its position
  return links ? { config: setLinkRows(config, items), focus } : { config: { ...config, [list]: items }, focus };
}

// Whether an item has anything typed in it (removing it then asks first).
export function hasContent(item: Item | undefined): boolean {
  if (!item) return false;
  return Object.entries(item).some(([k, v]) => k !== "slot" && k !== "type" && k !== "enabled" && k !== "actions" && (typeof v === "string" ? v.trim() !== "" : Array.isArray(v) ? v.length > 0 : false));
}
