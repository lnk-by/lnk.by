// Menu categories, editor side. A menu page's config holds
//   categoryGroups: [{ id, name, categories: [{ id, name }] }]
// and each dish (config.items[i]) holds categories: [ids]. Ids are stable, so renaming a category
// renames it on every dish; names translate like other texts ("name@<lang>"). The published page
// filters by them: OR within a group, AND across groups (shared/service/landingpage/categories.go).
import type { PageConfig } from "../api/types";

export interface Category {
  id: string;
  name: string;
  [k: string]: unknown; // "name@<lang>" translations
}
export interface CategoryGroup {
  id: string;
  name: string;
  categories: Category[];
  [k: string]: unknown;
}

type Item = Record<string, unknown>;

export const GROUPS = "categoryGroups";

export function groupsOf(config: PageConfig): CategoryGroup[] {
  const v = config[GROUPS];
  if (!Array.isArray(v)) return [];
  return (v as CategoryGroup[]).filter((g) => g && typeof g === "object").map((g) => ({ ...g, categories: Array.isArray(g.categories) ? g.categories : [] }));
}

export function itemCats(item: Item | undefined): string[] {
  const v = item?.categories;
  return Array.isArray(v) ? (v as unknown[]).filter((x): x is string => typeof x === "string" && x !== "") : [];
}

// A category's (or group's) name in lang: its translation, else the default name.
export function nameIn(obj: { name: string; [k: string]: unknown }, lang?: string): string {
  const tr = lang ? obj[`name@${lang}`] : undefined;
  return typeof tr === "string" && tr.trim() ? tr : obj.name ?? "";
}

// A new id unlike any other id of the page's categories and groups.
export function newId(config: PageConfig): string {
  const taken = new Set<string>();
  for (const g of groupsOf(config)) {
    taken.add(g.id);
    for (const c of g.categories) taken.add(c.id);
  }
  for (;;) {
    const id = "c" + Math.random().toString(36).slice(2, 8);
    if (!taken.has(id)) return id;
  }
}

const withGroups = (config: PageConfig, groups: CategoryGroup[]): PageConfig => ({ ...config, [GROUPS]: groups });

const items = (config: PageConfig): Item[] => (Array.isArray(config.items) ? (config.items as Item[]) : []);

// Drops the given category ids from every dish.
function unassign(config: PageConfig, ids: Set<string>): PageConfig {
  if (!ids.size) return config;
  return {
    ...config,
    items: items(config).map((it) => {
      const cats = itemCats(it);
      return cats.some((c) => ids.has(c)) ? { ...it, categories: cats.filter((c) => !ids.has(c)) } : it;
    }),
  };
}

export function addGroup(config: PageConfig, name: string): { config: PageConfig; id: string } {
  const id = newId(config);
  return { config: withGroups(config, [...groupsOf(config), { id, name, categories: [] }]), id };
}

// Sets a group's or category's name; with lang, its translation in that language.
export function renameCat(config: PageConfig, id: string, name: string, lang?: string): PageConfig {
  const key = lang ? `name@${lang}` : "name";
  return withGroups(
    config,
    groupsOf(config).map((g) =>
      g.id === id ? { ...g, [key]: name } : { ...g, categories: g.categories.map((c) => (c.id === id ? { ...c, [key]: name } : c)) },
    ),
  );
}

export function deleteGroup(config: PageConfig, id: string): PageConfig {
  const g = groupsOf(config).find((x) => x.id === id);
  if (!g) return config;
  const next = withGroups(config, groupsOf(config).filter((x) => x.id !== id));
  return unassign(next, new Set(g.categories.map((c) => c.id)));
}

export function moveGroup(config: PageConfig, id: string, d: number): PageConfig {
  const gs = groupsOf(config);
  const i = gs.findIndex((g) => g.id === id);
  const j = i + d;
  if (i < 0 || j < 0 || j >= gs.length) return config;
  [gs[i], gs[j]] = [gs[j], gs[i]];
  return withGroups(config, gs);
}

// Adds a category to a group; with assignTo, also puts the dish at that index in it.
export function addCategory(config: PageConfig, groupId: string, name: string, assignTo?: number, id = newId(config)): { config: PageConfig; id: string } {
  let next = withGroups(
    config,
    groupsOf(config).map((g) => (g.id === groupId ? { ...g, categories: [...g.categories, { id, name }] } : g)),
  );
  if (assignTo !== undefined) next = setItemCat(next, assignTo, id, true);
  return { config: next, id };
}

// Removes a category from its group and from every dish.
export function deleteCategory(config: PageConfig, id: string): PageConfig {
  const next = withGroups(config, groupsOf(config).map((g) => ({ ...g, categories: g.categories.filter((c) => c.id !== id) })));
  return unassign(next, new Set([id]));
}

export function setItemCat(config: PageConfig, index: number, id: string, on: boolean): PageConfig {
  return {
    ...config,
    items: items(config).map((it, i) => {
      if (i !== index) return it;
      const cats = itemCats(it).filter((c) => c !== id);
      return { ...it, categories: on ? [...cats, id] : cats };
    }),
  };
}

// How many dishes are in a category (or, for a group id, in any of its categories).
export function usage(config: PageConfig, id: string): number {
  const g = groupsOf(config).find((x) => x.id === id);
  const ids = new Set(g ? g.categories.map((c) => c.id) : [id]);
  return items(config).filter((it) => itemCats(it).some((c) => ids.has(c))).length;
}

// The groups as the preview's category menu shows them: names in lang (falling back to the default).
export function catsView(config: PageConfig, lang?: string) {
  return groupsOf(config).map((g) => ({
    id: g.id,
    name: nameIn(g, lang),
    cats: g.categories.map((c) => ({ id: c.id, name: nameIn(c, lang) })),
  }));
}
