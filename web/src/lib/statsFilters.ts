// Drill-down filters of the analytics dashboard (docs/ANALYTICS.md, "More analytics"): breakdown values the
// whole page is narrowed to. AND across dimensions, OR among the values of one. Kept in the page URL as
// repeated `f=dim:value` parameters, so a filtered view can be shared and reloaded, and sent to the server
// as repeated `filter=dim:value`.

/** The dimensions a view can be filtered by (the server's whitelist). */
export const FILTER_DIMS = [
  "referrer", "source", "qr", "ref", "utm_source", "utm_medium", "utm_campaign", "country", "city", "device", "os", "browser",
] as const;
export type FilterDim = (typeof FILTER_DIMS)[number];

/** dimension -> the values it is narrowed to (each list non-empty). */
export type StatsFilters = Partial<Record<FilterDim, string[]>>;

/** The URL parameter that carries the filters on the page. */
export const FILTER_PARAM = "f";
// as on the server
const MAX_FILTERS = 20;
const MAX_VALUE = 100;

export const isFilterDim = (d: string): d is FilterDim => (FILTER_DIMS as readonly string[]).includes(d);

/** "dim:value" pairs, dimensions in FILTER_DIMS order, values as added. */
export function encodeFilters(f: StatsFilters): string[] {
  const out: string[] = [];
  for (const d of FILTER_DIMS) for (const v of f[d] ?? []) out.push(`${d}:${v}`);
  return out;
}

/** Filters from "dim:value" pairs; unknown dimensions, empty or overlong values and duplicates are dropped. */
export function decodeFilters(pairs: string[]): StatsFilters {
  const f: StatsFilters = {};
  let n = 0;
  for (const p of pairs) {
    const i = p.indexOf(":");
    if (i <= 0) continue;
    const d = p.slice(0, i);
    const v = p.slice(i + 1);
    if (!isFilterDim(d) || !v || v.length > MAX_VALUE) continue;
    const vs = f[d] ?? [];
    if (vs.includes(v) || n >= MAX_FILTERS) continue;
    f[d] = [...vs, v];
    n++;
  }
  return f;
}

/** The filters of a page URL's query. */
export const filtersFromSearch = (q: URLSearchParams): StatsFilters => decodeFilters(q.getAll(FILTER_PARAM));

/** A copy of q with its filters replaced (other parameters kept). */
export function withFilters(q: URLSearchParams, f: StatsFilters): URLSearchParams {
  const out = new URLSearchParams(q);
  out.delete(FILTER_PARAM);
  for (const p of encodeFilters(f)) out.append(FILTER_PARAM, p);
  return out;
}

/** Adds the value to its dimension, or takes it out when it is there. */
export function toggleFilter(f: StatsFilters, d: FilterDim, v: string): StatsFilters {
  const vs = f[d] ?? [];
  const next = vs.includes(v) ? vs.filter((x) => x !== v) : [...vs, v];
  const out: StatsFilters = { ...f };
  if (next.length) out[d] = next;
  else delete out[d];
  return out;
}

export const hasFilter = (f: StatsFilters, d: FilterDim, v: string) => !!f[d]?.includes(v);
export const filterCount = (f: StatsFilters) => encodeFilters(f).length;
/** A stable string for effect dependencies. */
export const filtersKey = (f: StatsFilters) => encodeFilters(f).join("\n");
