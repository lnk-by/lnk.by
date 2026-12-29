// A link's click limits (totalLimit / dailyLimit / hourlyLimit, docs/CLICK_EVENTS.md "Click limits and
// bots"): edited as number fields where blank = no limit, sent as 0 for none, stored and returned as
// 2147483647 (NO_LIMIT) when unset. Only human clicks count; days and hours are UTC.
import type { ShortURL } from "../api/types";

export const NO_LIMIT = 2147483647; // math.MaxInt32, the server's "not set"

export type LimitPeriod = "total" | "day" | "hour";
export const LIMIT_PERIODS: LimitPeriod[] = ["total", "day", "hour"];

// How much of one limit is used (GET /stats/totals "limits"): human clicks counted against it.
export interface LimitUse {
  used: number;
  limit: number;
}
export type LimitUsage = Partial<Record<LimitPeriod, LimitUse>>;

// The three fields' text; "" = no limit.
export type LimitInputs = Record<LimitPeriod, string>;

export type LimitFields = Pick<ShortURL, "totalLimit" | "dailyLimit" | "hourlyLimit">;

const FIELD: Record<LimitPeriod, keyof LimitFields> = { total: "totalLimit", day: "dailyLimit", hour: "hourlyLimit" };

// isSet reports whether a stored limit is set (not 0, not NO_LIMIT, not missing).
export function isSet(n: number | null | undefined): n is number {
  return typeof n === "number" && n > 0 && n < NO_LIMIT;
}

// The field text of a stored limit: blank when it isn't set.
export function limitToInput(n: number | null | undefined): string {
  return isSet(n) ? String(n) : "";
}

// The fields of a link's stored limits.
export function inputsOf(su: Partial<LimitFields> | null | undefined): LimitInputs {
  return {
    total: limitToInput(su?.totalLimit),
    day: limitToInput(su?.dailyLimit),
    hour: limitToInput(su?.hourlyLimit),
  };
}

export type ParsedLimit = { value: number } | { error: true };

// The value to send for a field: 0 for blank (no limit), the number for a positive whole number below
// NO_LIMIT, otherwise an error (0, negatives, fractions, text, too large).
export function parseLimitInput(s: string): ParsedLimit {
  const v = s.trim();
  if (v === "") return { value: 0 };
  if (!/^\d+$/.test(v)) return { error: true };
  const n = Number(v);
  if (n < 1 || n >= NO_LIMIT) return { error: true };
  return { value: n };
}

// The request fields for the three inputs, or the first period whose input is invalid.
export function parseLimits(inputs: LimitInputs): { limits: LimitFields } | { invalid: LimitPeriod } {
  const out: LimitFields = { totalLimit: 0, dailyLimit: 0, hourlyLimit: 0 };
  for (const p of LIMIT_PERIODS) {
    const r = parseLimitInput(inputs[p]);
    if ("error" in r) return { invalid: p };
    out[FIELD[p]] = r.value;
  }
  return { limits: out };
}

// reachedPeriods lists the limits that are used up: the redirect refuses the link's clicks (429).
export function reachedPeriods(u: LimitUsage | null | undefined): LimitPeriod[] {
  if (!u) return [];
  return LIMIT_PERIODS.filter((p) => {
    const l = u[p];
    return !!l && l.used >= l.limit;
  });
}

// usageWithLimits keeps the counted use of a link but takes the limits from its (just saved) fields: a
// limit removed disappears, one added starts at the use already known for that period, else 0.
export function usageWithLimits(prev: LimitUsage | null | undefined, su: Partial<LimitFields>): LimitUsage | undefined {
  const out: LimitUsage = {};
  for (const p of LIMIT_PERIODS) {
    const n = su[FIELD[p]];
    if (isSet(n)) out[p] = { used: prev?.[p]?.used ?? 0, limit: n };
  }
  return Object.keys(out).length ? out : undefined;
}

// ---- The links list's Clicks column: Total | Today | This hour (docs/CLICK_EVENTS.md "Usage in the UI") ----

// GET /stats/totals: every link's human clicks lifetime ("totals"), today and this hour (UTC, the windows the
// daily / hourly limits count), and the use of the limits each link has set. The server sends "today" only
// to a plan with daily stats (statsLevel 2) and "hour" only with hourly stats (3): a missing map means the
// plan doesn't give that period — though a link's limit for it still shows its use in "limits".
export interface ClickCounts {
  totals: Record<string, number>;
  today?: Record<string, number>;
  hour?: Record<string, number>;
  limits: Record<string, LimitUsage>;
}

// availablePeriods lists the periods the answer of /stats/totals carries (the server gated them by the
// plan's statsLevel, and gives a superadmin everything): total always, today / this hour when sent.
export function availablePeriods(c: Pick<ClickCounts, "today" | "hour"> | null | undefined): LimitPeriod[] {
  return LIMIT_PERIODS.filter((p) => p === "total" || (p === "day" ? !!c?.today : !!c?.hour));
}

// pickPeriod is the remembered period if the plan still gives it, else total.
export function pickPeriod(stored: string | null | undefined, available: LimitPeriod[]): LimitPeriod {
  return available.includes(stored as LimitPeriod) ? (stored as LimitPeriod) : "total";
}

// One link's counts per period (undefined = the plan doesn't give it) and the use of its limits.
export interface LinkClicks {
  total?: number;
  day?: number;
  hour?: number;
  usage?: LimitUsage;
}

// linkClicks gathers a link's counts. A period with a limit counts what the limit counts (its use), which
// is also what the plan's own count would be; without a limit, the plan's count when it gives one.
export function linkClicks(c: ClickCounts | null | undefined, key: string, usage?: LimitUsage): LinkClicks {
  const own: Record<LimitPeriod, number | undefined> = {
    total: c ? c.totals[key] ?? 0 : undefined,
    day: c?.today ? c.today[key] ?? 0 : undefined,
    hour: c?.hour ? c.hour[key] ?? 0 : undefined,
  };
  const out: LinkClicks = { usage };
  for (const p of LIMIT_PERIODS) out[p] = usage?.[p]?.used ?? own[p];
  return out;
}

// The thin bar under a count with a limit: ok below 80% of it, warn from 80%, full at 100% (used up).
export type BarState = "ok" | "warn" | "full";
export const WARN_AT = 0.8;
export function barState(used: number, limit: number): BarState {
  if (used >= limit) return "full";
  return used >= limit * WARN_AT ? "warn" : "ok";
}

// The cell of one period: its count, and when the link has a limit for it, the limit, the bar's fill
// (0..1) and state.
export interface ClicksCell {
  count?: number;
  limit?: number;
  fill?: number;
  state?: BarState;
}
export function clicksCell(lc: LinkClicks, p: LimitPeriod): ClicksCell {
  const use = lc.usage?.[p];
  if (!use) return { count: lc[p] };
  return { count: use.used, limit: use.limit, fill: Math.min(1, use.limit > 0 ? use.used / use.limit : 1), state: barState(use.used, use.limit) };
}

// cellText is "37 / 100" with a limit, "37" without, "—" when the count is unknown.
export function cellText(cell: ClicksCell, fmt: (n: number) => string = String): string {
  if (cell.count === undefined) return "—";
  return cell.limit !== undefined ? `${fmt(cell.count)} / ${fmt(cell.limit)}` : fmt(cell.count);
}

// warnPeriods lists the link's other periods (not the one shown) whose limit is at least 80% used: the
// cell marks them with ⚠ so a limit about to stop the link isn't hidden behind the chosen period.
export function warnPeriods(usage: LimitUsage | null | undefined, shown: LimitPeriod): LimitPeriod[] {
  if (!usage) return [];
  return LIMIT_PERIODS.filter((p) => p !== shown && !!usage[p] && barState(usage[p].used, usage[p].limit) !== "ok");
}

// tooltipPeriods are the periods the cell's tooltip lists: those the plan gives, and any with a limit.
export function tooltipPeriods(lc: LinkClicks, available: LimitPeriod[]): { p: LimitPeriod; cell: ClicksCell }[] {
  return LIMIT_PERIODS.filter((p) => available.includes(p) || !!lc.usage?.[p]).map((p) => ({ p, cell: clicksCell(lc, p) }));
}

// sortValue orders the Clicks column by the chosen period; an unknown count sorts as -1 (below 0).
export function sortValue(lc: LinkClicks | null | undefined, p: LimitPeriod): number {
  return lc?.[p] ?? -1;
}
