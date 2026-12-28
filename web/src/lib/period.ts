import { t } from "./i18n";

// Calendar-date helpers for the analytics dashboard. Dates are "YYYY-MM-DD" strings in the viewer's
// chosen time zone; arithmetic is pure calendar math (via UTC), so DST never shifts a day.

const DAY_MS = 86_400_000;

export const localZone = (): string => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
};

/** Today's date in a time zone. */
export function todayIn(tz: string): string {
  try {
    return new Intl.DateTimeFormat("en-CA", { timeZone: tz, year: "numeric", month: "2-digit", day: "2-digit" }).format(new Date());
  } catch {
    return new Date().toISOString().slice(0, 10);
  }
}

const toMs = (d: string) => Date.parse(d + "T00:00:00Z");
const fromMs = (t: number) => new Date(t).toISOString().slice(0, 10);

export const addDays = (d: string, n: number) => fromMs(toMs(d) + n * DAY_MS);
export const daysBetween = (a: string, b: string) => Math.round((toMs(b) - toMs(a)) / DAY_MS);

/** The same calendar day n years away (Feb 29 -> Feb 28). */
export function addYears(d: string, n: number): string {
  const y = Number(d.slice(0, 4)) + n;
  const md = d.slice(5);
  return md === "02-29" && !(y % 4 === 0 && (y % 100 !== 0 || y % 400 === 0)) ? `${y}-02-28` : `${y}-${md}`;
}

/** Inclusive dates from..to (capped). */
export function datesIn(from: string, to: string, cap = 800): string[] {
  const out: string[] = [];
  for (let t = toMs(from), end = toMs(to); t <= end && out.length < cap; t += DAY_MS) out.push(fromMs(t));
  return out;
}

export interface Range {
  from: string;
  to: string;
}

export type CompareMode = "none" | "previous" | "year" | "custom";

/** The period a range is compared with: the same length right before it, a year before, or from a chosen start. */
export function compareRange(r: Range, mode: CompareMode, customFrom?: string): Range | null {
  const len = daysBetween(r.from, r.to);
  switch (mode) {
    case "previous": {
      const to = addDays(r.from, -1);
      return { from: addDays(to, -len), to };
    }
    case "year":
      return { from: addYears(r.from, -1), to: addYears(r.to, -1) };
    case "custom":
      return customFrom ? { from: customFrom, to: addDays(customFrom, len) } : null;
    default:
      return null;
  }
}

export interface Preset {
  id: string;
  days: number; // 1 = today only
}

export const PRESETS: Preset[] = [
  { id: "today", days: 1 },
  { id: "7d", days: 7 },
  { id: "30d", days: 30 },
  { id: "90d", days: 90 },
  { id: "12m", days: 365 },
];

/** A preset's button label in the UI language (computed per render: the language can change). */
export function presetLabel(id: string): string {
  switch (id) {
    case "today":
      return t("Today");
    case "7d":
      return t("7d");
    case "30d":
      return t("30d");
    case "90d":
      return t("90d");
    case "12m":
      return t("12m");
    default:
      return id;
  }
}

export const presetRange = (p: Preset, tz: string): Range => {
  const to = todayIn(tz);
  return { from: addDays(to, -(p.days - 1)), to };
};

export type Granularity = "hour" | "day" | "week";

/** Hours for up to 2 days, days up to ~4 months, weeks beyond. */
export const granularityOf = (r: Range): Granularity => {
  const n = daysBetween(r.from, r.to) + 1;
  return n <= 2 ? "hour" : n <= 120 ? "day" : "week";
};

const pad2 = (n: number) => String(n).padStart(2, "0");

export interface Points {
  labels: string[];
  ticks: (string | undefined)[];
  values: number[];
}

/**
 * The points of a click series over a range at a granularity, from a summary's byHourDate (hours) or
 * byDay (days, weeks). Weeks are 7-day buckets from the range start, so two ranges of the same length
 * line up point by point.
 */
export function points(r: Range, g: Granularity, byDay: Record<string, number> = {}, byHourDate: Record<string, number[]> = {}): Points {
  const dates = datesIn(r.from, r.to);
  const labels: string[] = [];
  const values: number[] = [];
  const ticks: (string | undefined)[] = [];
  if (g === "hour") {
    // one day: hours only (the date is in the range, and a comparison line drawn here isn't that date)
    const oneDay = dates.length === 1;
    for (const d of dates) {
      for (let h = 0; h < 24; h++) {
        labels.push(`${d} ${pad2(h)}:00`);
        values.push(byHourDate[d]?.[h] ?? 0);
        ticks.push(h === 0 && !oneDay ? d.slice(5) : h % 6 === 0 ? pad2(h) : undefined);
      }
    }
    return { labels, ticks, values };
  }
  if (g === "day") {
    const step = Math.max(1, Math.round(dates.length / 8));
    dates.forEach((d, i) => {
      labels.push(d);
      values.push(byDay[d] ?? 0);
      ticks.push(i % step === 0 || i === dates.length - 1 ? d.slice(5) : undefined);
    });
    return { labels, ticks, values };
  }
  const weeks = Math.ceil(dates.length / 7);
  const step = Math.max(1, Math.round(weeks / 8));
  for (let w = 0; w < weeks; w++) {
    const chunk = dates.slice(w * 7, w * 7 + 7);
    labels.push(`${chunk[0]} – ${chunk[chunk.length - 1]}`);
    values.push(chunk.reduce((a, d) => a + (byDay[d] ?? 0), 0));
    ticks.push(w % step === 0 || w === weeks - 1 ? chunk[0].slice(5) : undefined);
  }
  return { labels, ticks, values };
}

/** 24 hour-of-day values from a summary's byHour. */
export const hourOfDay = (byHour: Record<string, number> = {}) => Array.from({ length: 24 }, (_, h) => byHour[pad2(h)] ?? 0);
