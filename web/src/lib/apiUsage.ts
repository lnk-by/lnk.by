// API usage analytics (docs/AUDIT.md, "API usage analytics"): drill-down filters over the audit log's
// dimensions, kept in the page URL as repeated `af=dim:value` (so they don't mix with the click analytics'
// `f=`), sent to the server as repeated `filter=dim:value`. AND across dimensions, OR among one's values.

/** The dimensions (the server's whitelist; "org" only in the platform view). */
export const API_DIMS = [
  "kind", "token", "actor", "client", "route", "method", "action", "object", "result", "statusClass", "status", "org",
] as const;
export type ApiDim = (typeof API_DIMS)[number];

/** dimension -> the values it is narrowed to (each list non-empty). */
export type ApiFilters = Partial<Record<ApiDim, string[]>>;

export const API_FILTER_PARAM = "af";
// as on the server
const MAX_FILTERS = 20;
const MAX_VALUE = 200;

export const isApiDim = (d: string): d is ApiDim => (API_DIMS as readonly string[]).includes(d);

/** "dim:value" pairs, dimensions in API_DIMS order, values as added. */
export function encodeApiFilters(f: ApiFilters): string[] {
  const out: string[] = [];
  for (const d of API_DIMS) for (const v of f[d] ?? []) out.push(`${d}:${v}`);
  return out;
}

/** Filters from "dim:value" pairs (the value is everything after the first colon: routes have colons). */
export function decodeApiFilters(pairs: string[], platform = false): ApiFilters {
  const f: ApiFilters = {};
  let n = 0;
  for (const p of pairs) {
    const i = p.indexOf(":");
    if (i <= 0) continue;
    const d = p.slice(0, i);
    const v = p.slice(i + 1);
    if (!isApiDim(d) || (d === "org" && !platform) || !v || v.length > MAX_VALUE) continue;
    const vs = f[d] ?? [];
    if (vs.includes(v) || n >= MAX_FILTERS) continue;
    f[d] = [...vs, v];
    n++;
  }
  return f;
}

export const apiFiltersFromSearch = (q: URLSearchParams, platform = false): ApiFilters =>
  decodeApiFilters(q.getAll(API_FILTER_PARAM), platform);

/** A copy of q with its filters replaced (other parameters kept). */
export function withApiFilters(q: URLSearchParams, f: ApiFilters): URLSearchParams {
  const out = new URLSearchParams(q);
  out.delete(API_FILTER_PARAM);
  for (const p of encodeApiFilters(f)) out.append(API_FILTER_PARAM, p);
  return out;
}

/** Adds the value to its dimension, or takes it out when it is there. */
export function toggleApiFilter(f: ApiFilters, d: ApiDim, v: string): ApiFilters {
  const vs = f[d] ?? [];
  const next = vs.includes(v) ? vs.filter((x) => x !== v) : [...vs, v];
  const out: ApiFilters = { ...f };
  if (next.length) out[d] = next;
  else delete out[d];
  return out;
}

export const hasApiFilter = (f: ApiFilters, d: ApiDim, v: string) => !!f[d]?.includes(v);
export const apiFiltersKey = (f: ApiFilters) => encodeApiFilters(f).join("\n");

/** Failed calls as a share of all (0..1); 0 without calls. */
export const failureRate = (calls: number, failures: number) => (calls > 0 ? failures / calls : 0);

/** The client families that are scripts or HTTP libraries (the rest are browsers or "other"). */
const SCRIPT_CLIENTS = new Set(["curl", "wget", "python", "go", "node", "postman", "insomnia", "java", "ruby", "php", "powershell"]);
export const isScriptClient = (v: string) => SCRIPT_CLIENTS.has(v);

/** The audit log's own filters (AuditLog) that show the same entries as some drill-down filters. */
export interface LogFilters {
  from?: string;
  to?: string;
  actorKind?: string;
  actor?: string;
  action?: string;
  result?: string;
  org?: string;
}

/**
 * The audit-log filters for a range and drill-down filters, or null when the log can't show the same entries
 * (it has no route, method, status or client filter, and takes one value per column; its actor filter is a
 * substring, so a token or actor value may match a few more).
 */
export function logFiltersFor(range: { from: string; to: string }, f: ApiFilters): LogFilters | null {
  const out: LogFilters = { from: range.from, to: range.to };
  for (const d of API_DIMS) {
    const vs = f[d];
    if (!vs?.length) continue;
    if (vs.length > 1) return null;
    const v = vs[0];
    switch (d) {
      case "kind":
        if (out.actorKind && out.actorKind !== v) return null;
        out.actorKind = v;
        break;
      case "token":
        if (out.actor || (out.actorKind && out.actorKind !== "api_token")) return null;
        out.actor = v;
        out.actorKind = "api_token";
        break;
      case "actor":
        if (out.actor || v === "(support)") return null;
        out.actor = v;
        break;
      case "action":
        out.action = v;
        break;
      case "result":
        out.result = v;
        break;
      case "org":
        if (v === "(platform)") return null;
        out.org = v;
        break;
      default:
        return null;
    }
  }
  return out;
}

/** Ranked rows of one breakdown, with the previous period's values when compared. */
export function rankedRows(cur?: Record<string, number>, prev?: Record<string, number> | null): { key: string; value: number; prev?: number }[] {
  const keys = new Set([...Object.keys(cur ?? {}), ...Object.keys(prev ?? {})]);
  return [...keys]
    .map((k) => ({ key: k, value: cur?.[k] ?? 0, prev: prev ? (prev[k] ?? 0) : undefined }))
    .filter((r) => r.value > 0 || (r.prev ?? 0) > 0);
}
