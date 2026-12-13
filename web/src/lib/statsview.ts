import type { Datum } from "../components/charts";
import type { Stats } from "../api/types";

// Shared shapers for the stats views (single link + aggregated campaign).

const DAY_MS = 86_400_000;
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

// Prettier labels for the user-agent buckets the API returns (device_desktop, os_windows…).
export function agentLabel(key: string): string {
  const [group, ...rest] = key.split("_");
  const name = rest.join(" ");
  const g = group === "device" ? "" : group === "os" ? "OS: " : group === "browser" ? "" : group + ": ";
  return (g + name).replace(/\b\w/g, (c) => c.toUpperCase());
}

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

// Clicks per month for a single calendar year (Jan–Dec), zero-filled — the by-month overview.
// Showing all twelve months keeps a one-month spike as one bar among twelve, not a full block.
export function monthlyYear(byDay: Record<string, number>, year: number): Datum[] {
  const sums = new Array<number>(12).fill(0);
  for (const [date, n] of Object.entries(byDay)) {
    if (Number(date.slice(0, 4)) === year) sums[Number(date.slice(5, 7)) - 1] += n;
  }
  return sums.map((value, i) => ({ label: `${MONTHS[i]} ${year}`, value, tick: MONTHS[i] }));
}

// Earliest data year .. current year, to bound the month-view year stepper.
export function yearSpan(byDay: Record<string, number>): { min: number; max: number } {
  const cur = new Date().getUTCFullYear();
  const years = Object.keys(byDay)
    .map((d) => Number(d.slice(0, 4)))
    .filter((y) => !Number.isNaN(y));
  return { min: years.length ? Math.min(...years) : cur, max: cur };
}

// byHourDate is {YYYY-MM-DD -> [24] clicks/hour}. The chronological per-hour timeline over the
// [from, to] window: one bar per hour, zero-filled, with a day marker tick at each midnight.
export function hourlyTimeline(byHourDate: Record<string, number[]>, from: string, to: string): Datum[] {
  const out: Datum[] = [];
  for (const date of datesInRange(from, to)) {
    const hours = byHourDate[date];
    for (let h = 0; h < 24; h++) {
      out.push({
        label: `${date} ${String(h).padStart(2, "0")}:00`,
        value: hours?.[h] ?? 0,
        tick: h === 0 ? date.slice(5) : undefined,
      });
    }
  }
  return out;
}

// The hour-of-day profile (24 buckets) summed across the selected [from, to] window.
export function hourOfDayRange(byHourDate: Record<string, number[]>, from: string, to: string): Datum[] {
  const sum = new Array<number>(24).fill(0);
  for (const date of datesInRange(from, to)) {
    const hours = byHourDate[date];
    if (hours) for (let h = 0; h < 24; h++) sum[h] += hours[h] ?? 0;
  }
  return sum.map((value, h) => {
    const hh = String(h).padStart(2, "0");
    return { label: `${hh}:00`, value, tick: hh };
  });
}

// Merge many links' Stats into one aggregate (summing total and each breakdown map).
export function mergeStats(all: Stats[], key = ""): Stats {
  const out: Stats = { key, total: 0, byDay: {}, byHour: {}, byHourDate: {}, byAgent: {}, byCountry: {} };
  const add = (into: Record<string, number>, from: Record<string, number>) => {
    for (const [k, v] of Object.entries(from)) into[k] = (into[k] ?? 0) + v;
  };
  for (const s of all) {
    out.total += s.total;
    add(out.byDay, s.byDay);
    add(out.byHour, s.byHour);
    add(out.byAgent, s.byAgent);
    add(out.byCountry, s.byCountry);
    for (const [date, hours] of Object.entries(s.byHourDate)) {
      const into = (out.byHourDate[date] ??= new Array<number>(24).fill(0));
      hours.forEach((n, h) => {
        into[h] += n;
      });
    }
  }
  return out;
}
