import { fmtNum, t } from "../lib/i18n";

// Tiny dependency-free charts (CSS/flex bars) for the analytics view.

export interface Datum {
  label: string;
  value: number;
  /** optional sub-label shown under the bar (e.g. a short date) */
  tick?: string;
}

/** A vertical bar chart. Bars scale to the max value; the last bar is emphasized. Pass minWidth
 * (px) to keep bars legible for dense series — the caller wraps it in a horizontally-scrolling box. */
export function BarChart({ data, emptyText, minWidth, tone }: { data: Datum[]; emptyText?: string; minWidth?: number; tone?: "danger" }) {
  if (data.length === 0) return <div className="chart-empty">{emptyText ?? t("No data yet")}</div>;
  const max = Math.max(1, ...data.map((d) => d.value));
  return (
    <div className={`vbars${tone ? ` vbars-${tone}` : ""}`} style={minWidth ? { minWidth } : undefined}>
      {data.map((d, i) => (
        <div className="vbar" key={d.label} title={`${d.label}: ${fmtNum(d.value)}`}>
          <span className="vbar-fill" style={{ height: `${Math.round((d.value / max) * 100)}%` }} data-last={i === data.length - 1 || undefined} />
          {d.tick !== undefined && <em className="vbar-tick">{d.tick}</em>}
        </div>
      ))}
    </div>
  );
}

/** A ranked list of horizontal bars (country / device breakdowns). */
export function RankedBars({ data, emptyText }: { data: Datum[]; emptyText?: string }) {
  if (data.length === 0) return <div className="chart-empty">{emptyText ?? t("No data yet")}</div>;
  const max = Math.max(1, ...data.map((d) => d.value));
  return (
    <div className="hbars">
      {data.map((d) => (
        <div className="hbar" key={d.label}>
          <span className="hbar-label">{d.label}</span>
          <span className="hbar-track">
            <span className="hbar-fill" style={{ width: `${Math.round((d.value / max) * 100)}%` }} />
          </span>
          <span className="hbar-value tnum">{fmtNum(d.value)}</span>
        </div>
      ))}
    </div>
  );
}

/** Sort a {key->count} map into descending ranked data, optionally limited to top N. */
export function ranked(map: Record<string, number>, top?: number): Datum[] {
  const out = Object.entries(map)
    .map(([label, value]) => ({ label, value }))
    .sort((a, b) => b.value - a.value);
  return top ? out.slice(0, top) : out;
}
