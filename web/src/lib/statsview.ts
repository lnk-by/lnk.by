import type { Datum } from "../components/charts";
import type { Stats } from "../api/types";

// Shared shapers for the stats views (single link + aggregated campaign).

// Prettier labels for the user-agent buckets the API returns (device_desktop, os_windows…).
export function agentLabel(key: string): string {
  const [group, ...rest] = key.split("_");
  const name = rest.join(" ");
  const g = group === "device" ? "" : group === "os" ? "OS: " : group === "browser" ? "" : group + ": ";
  return (g + name).replace(/\b\w/g, (c) => c.toUpperCase());
}

// byDay is a {YYYY-MM-DD -> clicks} map. Render a continuous window of the last `days`
// calendar days (UTC, matching the backend buckets), filling 0 for days with no clicks.
export function dailySeries(byDay: Record<string, number>, days = 30): Datum[] {
  const today = new Date();
  const out: Datum[] = [];
  for (let i = days - 1; i >= 0; i--) {
    const d = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth(), today.getUTCDate() - i));
    const date = d.toISOString().slice(0, 10);
    const idx = days - 1 - i;
    const showTick = idx % 5 === 0 || i === 0;
    out.push({ label: date, value: byDay[date] ?? 0, tick: showTick ? date.slice(5) : undefined });
  }
  return out;
}

// byHour is a {"00".."23" -> clicks} map; render all 24 hours, filling gaps with 0.
export function hourSeries(byHour: Record<string, number>): Datum[] {
  return Array.from({ length: 24 }, (_, h) => {
    const hh = String(h).padStart(2, "0");
    return { label: `${hh}:00`, value: byHour[hh] ?? 0, tick: hh };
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
      const into = (out.byHourDate[date] ??= new Array(24).fill(0));
      hours.forEach((n, h) => { into[h] += n; });
    }
  }
  return out;
}
