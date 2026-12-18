import type { Datum } from "../components/charts";

// Date-series shapers for the fraud trend chart (UTC dates).

const DAY_MS = 86_400_000;

// Inclusive list of "YYYY-MM-DD" dates from `from` to `to` (UTC), capped so a stray range can't
// loop unbounded. Returns [] if the range is empty or inverted.
export function datesInRange(from: string, to: string, cap = 400): string[] {
  const start = Date.parse(from + "T00:00:00Z");
  const end = Date.parse(to + "T00:00:00Z");
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) return [];
  const out: string[] = [];
  for (let t = start; t <= end && out.length < cap; t += DAY_MS) {
    out.push(new Date(t).toISOString().slice(0, 10));
  }
  return out;
}

// byDay is a {YYYY-MM-DD -> clicks} map. Render a continuous [from, to] window (UTC, matching the
// backend buckets), filling 0 for days with no clicks; ticks are spaced to ~8 labels.
export function dailyRange(byDay: Record<string, number>, from: string, to: string): Datum[] {
  const dates = datesInRange(from, to);
  const step = Math.max(1, Math.round(dates.length / 8));
  return dates.map((date, i) => ({
    label: date,
    value: byDay[date] ?? 0,
    tick: i % step === 0 || i === dates.length - 1 ? date.slice(5) : undefined,
  }));
}
