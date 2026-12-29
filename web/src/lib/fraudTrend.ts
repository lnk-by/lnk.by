import { datesIn } from "./period";

// The superadmin fraud-trend chart (docs/FRAUD_EVENTS.md): GET /admin/fraud-trend?by=detector returns a day
// per row, in the viewer's time zone, with its count per detector. This shapes a window of it into the
// SeriesChart's points: one series per detector, the busiest first.

export interface FraudDay {
  date: string; // YYYY-MM-DD in the requested time zone
  count: number;
  by?: Record<string, number>; // detector -> count ("" = history from before the breakdown)
}

/** Series drawn on their own; the rest are summed into OTHER (the categorical palette has 5 slots). */
export const MAX_DETECTOR_SERIES = 4;
export const OTHER = "(other)";

export interface FraudSeries {
  detector: string; // a detector, or OTHER
  slot: number; // categorical colour 1..MAX, 0 for OTHER
  values: number[];
}

export interface FraudPoints {
  labels: string[];
  ticks: (string | undefined)[];
  series: FraudSeries[];
  total: number;
}

/** The window [from, to], zero-filled, split by detector: the busiest first (ties by name), at most
 * MAX_DETECTOR_SERIES of them, the rest summed as OTHER. Detectors with nothing in the window are left out. */
export function fraudPoints(data: FraudDay[], from: string, to: string): FraudPoints {
  const labels = datesIn(from, to);
  const step = Math.max(1, Math.round(labels.length / 8));
  const ticks = labels.map((d, i) => (i % step === 0 || i === labels.length - 1 ? d.slice(5) : undefined));

  const byDate = new Map(data.map((d) => [d.date, d.by ?? (d.count ? { "": d.count } : {})]));
  const totals = new Map<string, number>();
  for (const d of labels) {
    for (const [det, n] of Object.entries(byDate.get(d) ?? {})) totals.set(det, (totals.get(det) ?? 0) + n);
  }
  const ranked = [...totals].filter(([, n]) => n > 0).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).map(([det]) => det);
  const own = ranked.length > MAX_DETECTOR_SERIES + 1 ? ranked.slice(0, MAX_DETECTOR_SERIES) : ranked;
  const rest = new Set(ranked.slice(own.length));

  const series: FraudSeries[] = own.map((detector, i) => ({
    detector,
    slot: i + 1,
    values: labels.map((d) => byDate.get(d)?.[detector] ?? 0),
  }));
  if (rest.size > 0) {
    series.push({
      detector: OTHER,
      slot: 0,
      values: labels.map((d) => Object.entries(byDate.get(d) ?? {}).reduce((s, [det, n]) => s + (rest.has(det) ? n : 0), 0)),
    });
  }
  const total = [...totals.values()].reduce((s, n) => s + n, 0);
  return { labels, ticks, series, total };
}
