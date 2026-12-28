// Weekday × hour of day: the clicks of a range in a 7×24 grid, from a summary's byHourDate (local date ->
// 24 hourly counts in the viewer's time zone).

/** 0 = Sunday, 1 = Monday: the first day of a week row. */
export type WeekStart = 0 | 1;

// Regions whose week starts on Sunday (CLDR), for runtimes without Intl.Locale week info.
const SUNDAY_REGIONS = new Set([
  "US", "CA", "IL", "JP", "BR", "MX", "IN", "PH", "KR", "TW", "HK", "ZA", "AU", "SA", "PE", "CO", "VE", "GT", "PR",
]);
// a language-only locale's usual region, for the same fallback
const LIKELY_REGION: Record<string, string> = { en: "US", he: "IL", iw: "IL", ja: "JP", pt: "BR", ko: "KR", ru: "RU", de: "DE", fr: "FR", es: "ES", uk: "UA" };

/** The first day of the week in a locale ("he" → Sunday, "ru" → Monday, "en-GB" → Monday). Saturday-first locales get Monday. */
export function weekStartFor(locale: string): WeekStart {
  try {
    const L = new Intl.Locale(locale) as Intl.Locale & { getWeekInfo?: () => { firstDay: number }; weekInfo?: { firstDay: number } };
    const info = L.getWeekInfo?.() ?? L.weekInfo;
    if (info?.firstDay) return info.firstDay === 7 ? 0 : 1;
    const region = L.region ?? LIKELY_REGION[L.language];
    return region && SUNDAY_REGIONS.has(region) ? 0 : 1;
  } catch {
    return 1;
  }
}

/** Day of the week of a "YYYY-MM-DD" calendar date: 0 = Sunday. */
export const weekdayOf = (date: string) => new Date(date + "T00:00:00Z").getUTCDay();

/** The weekday (0 = Sunday) of each grid row, starting at start. */
export const rowDays = (start: WeekStart) => Array.from({ length: 7 }, (_, i) => (i + start) % 7);

/**
 * The grid: rows are weekdays from start (rowDays), columns hours 0..23, cells the clicks summed over every
 * date of that weekday.
 */
export function weekHourGrid(byHourDate: Record<string, number[]> = {}, start: WeekStart = 1): number[][] {
  const grid = Array.from({ length: 7 }, () => new Array<number>(24).fill(0));
  for (const [date, hours] of Object.entries(byHourDate)) {
    const row = (weekdayOf(date) - start + 7) % 7;
    hours.forEach((n, h) => {
      if (h < 24) grid[row][h] += n || 0;
    });
  }
  return grid;
}

/**
 * A cell's colour step 0..steps: 0 only for no clicks, otherwise 1..steps on a square-root scale (a few busy
 * hours do not wash the rest out).
 */
export function heatStep(n: number, max: number, steps = 5): number {
  if (n <= 0 || max <= 0) return 0;
  return Math.max(1, Math.min(steps, Math.ceil(Math.sqrt(n / max) * steps)));
}
