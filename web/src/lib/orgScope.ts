// Superadmin list scope (docs/AUTHZ.md, "Superadmin list scope"): the resource lists are the active
// organization's by default; a superadmin may ask for every organization's with ?scope=all, both on the
// API and in the page's own URL (so a link back reopens the same view).

/** The ?scope= value that widens a list to every organization (superadmin only). */
export const SCOPE_ALL = "all";

/** The query string a list endpoint takes for the scope: "?scope=all" for every organization, else "". */
export function scopeQuery(all?: boolean): string {
  return all ? `?scope=${SCOPE_ALL}` : "";
}

/** Whether a page URL's search string asks for every organization. */
export function wantsAllOrgs(search: string | URLSearchParams): boolean {
  const p = typeof search === "string" ? new URLSearchParams(search) : search;
  return p.get("scope") === SCOPE_ALL;
}

/** How an item's organization shows in the Organization column. */
export interface OrgLabel {
  name: string; // the org's name, or "" when unknown (e.g. no longer listed)
  short: string; // the first 8 characters of its id: tells same-named organizations apart
  title: string; // the full name and id, for a tooltip
}

/**
 * The Organization cell of an item: its org's name (from one GET /admin/organizations, as a map) plus a
 * short id. null when the item has no organization (an ownerless guest link).
 */
export function orgLabel(id: string | null | undefined, names: ReadonlyMap<string, string>): OrgLabel | null {
  if (!id) return null;
  const name = names.get(id) ?? "";
  return { name, short: id.slice(0, 8), title: name ? `${name} · ${id}` : id };
}
