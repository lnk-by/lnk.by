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
