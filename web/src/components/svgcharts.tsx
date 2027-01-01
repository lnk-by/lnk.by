import { useEffect, useLayoutEffect, useState, type ReactNode } from "react";
import { dir, fmtNum, t } from "../lib/i18n";

// Dependency-free SVG charts for analytics: a time series (line or bars) that can carry a faint
// comparison series (previous period) or several categorical series (comparing links/campaigns),
// with a hover crosshair + tooltip, a legend for 2+ series and a table view. Colours come from the
// --series-N CSS variables (validated for colour-blind separation per theme, see index.css).

export interface Series {
  id: string;
  label: string;
  values: number[];
  /** per-point label for the tooltip (e.g. the comparison period's own dates); defaults to the x label */
  pointLabels?: string[];
  /** categorical colour slot 1..5 (default 1); 0 is the neutral grey of an "Other" remainder (drawn dashed) */
  slot?: number;
  /** comparison style: same hue as its slot, dashed and faint */
  compare?: boolean;
}

const color = (s: Series) => (s.slot === 0 ? "var(--slate-2)" : `var(--series-${s.slot ?? 1})`);
// a dashed stroke tells the comparison and the "Other" remainder from the series, besides their colour
const dashed = (s: Series) => s.compare || s.slot === 0;

/** "+12%", "−5%", "new" or "" (no comparison). */
export function delta(cur: number, prev: number | undefined): { text: string; dir: "up" | "down" | "flat" } | null {
  if (prev === undefined) return null;
  if (prev === 0) return cur === 0 ? { text: "0%", dir: "flat" } : { text: t("new"), dir: "up" };
  const pct = Math.round(((cur - prev) / prev) * 100);
  if (pct === 0) return { text: "0%", dir: "flat" };
  return { text: `${pct > 0 ? "+" : "−"}${Math.abs(pct)}%`, dir: pct > 0 ? "up" : "down" };
}

/** `invert`: a rise is bad news (e.g. failures), so it gets the "down" colour and a fall the "up" one. */
export function DeltaChip({ cur, prev, title, invert }: { cur: number; prev?: number; title?: string; invert?: boolean }) {
  const d = delta(cur, prev);
  if (!d) return null;
  const arrow = d.dir === "up" ? "▲" : d.dir === "down" ? "▼" : "";
  const tone = invert && d.dir !== "flat" ? (d.dir === "up" ? "down" : "up") : d.dir;
  return (
    <span className={`delta delta-${tone}`} title={title ?? t("previous: {value}", { value: prev ?? 0 })}>
      {arrow && <span aria-hidden="true">{arrow} </span>}
      {d.text}
    </span>
  );
}

// A "nice" axis maximum and step (1/2/5 × 10^n) for about four gridlines.
function niceScale(max: number): { top: number; step: number } {
  if (max <= 0) return { top: 4, step: 1 };
  const raw = max / 4;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag;
  return { top: Math.max(step, Math.ceil(max / step) * step), step: Math.max(1, step) };
}

const fmt = (n: number) => fmtNum(n);
const short = (n: number) => (n >= 1e6 ? `${+(n / 1e6).toFixed(1)}M` : n >= 1e3 ? `${+(n / 1e3).toFixed(1)}k` : String(n));

// The rendered width of an element, tracked with a ResizeObserver. A callback ref, so it also attaches
// when the element first appears after an empty or table view.
function useWidth(): [(el: HTMLDivElement | null) => void, number] {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  const [w, setW] = useState(600);
  useLayoutEffect(() => {
    if (!el) return;
    setW(el.clientWidth || 600);
    const ro = new ResizeObserver(() => setW(el.clientWidth || 600));
    ro.observe(el);
    return () => ro.disconnect();
  }, [el]);
  return [setEl, w];
}

/**
 * A time series: x positions share `labels` (index-aligned across series), `ticks` are the axis labels
 * to show (undefined = no tick). `kind` "bar" groups the series side by side per x.
 */
export function SeriesChart({
  labels,
  ticks,
  series,
  kind = "line",
  height = 190,
  unit,
  emptyText,
  actions,
  legend: ownLegend,
}: {
  labels: string[];
  ticks?: (string | undefined)[];
  series: Series[];
  /** stacked: filled areas on top of each other (a breakdown whose parts add up); the tooltip shows the total */
  kind?: "line" | "bar" | "stacked";
  height?: number;
  unit?: string;
  emptyText?: string;
  actions?: ReactNode;
  /** the caller's own legend in place of the built-in one (e.g. checkboxes that pick the series) */
  legend?: ReactNode;
}) {
  const [wrapRef, width] = useWidth();
  const unitText = unit ?? t("clicks");
  const [hover, setHover] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  useEffect(() => setHover(null), [labels.length]);

  const n = labels.length;
  const stacked = kind === "stacked";
  // stacked: each series' running total over the series below it (series order, bottom first)
  const cum = stacked
    ? series.reduce<number[][]>((acc, s) => [...acc, labels.map((_, i) => (acc[acc.length - 1]?.[i] ?? 0) + (s.values[i] ?? 0))], [])
    : [];
  const max = stacked ? Math.max(0, ...(cum[cum.length - 1] ?? [])) : Math.max(0, ...series.flatMap((s) => s.values));
  const { top, step } = niceScale(max);
  const padL = 40, padR = 10, padT = 10, padB = 24;
  const plotW = Math.max(10, width - padL - padR);
  const plotH = height - padT - padB;
  const band = n > 0 ? plotW / n : plotW;
  const xLine = (i: number) => padL + (n <= 1 ? plotW / 2 : (i * plotW) / (n - 1));
  const xBand = (i: number) => padL + i * band + band / 2;
  const x = kind === "bar" ? xBand : xLine;
  const y = (v: number) => padT + plotH - (v / top) * plotH;

  const legend = ownLegend ?? (series.length >= 2 && (
    <div className="chart-legend" role="list">
      {series.map((s) => (
        <span key={s.id} className="chart-legend-item" role="listitem">
          <svg width="18" height="10" aria-hidden="true">
            {kind !== "line" && !s.compare ? (
              <rect x="2" y="1" width="14" height="8" rx="2" fill={color(s)} />
            ) : (
              <line x1="1" y1="5" x2="17" y2="5" stroke={color(s)} strokeWidth="2" strokeDasharray={dashed(s) ? "4 3" : undefined} opacity={s.compare ? 0.6 : 1} />
            )}
          </svg>
          {s.label}
        </span>
      ))}
    </div>
  ));

  const head = (
    <div className="chart-tools">
      {legend}
      <span style={{ flex: 1 }} />
      {actions}
      <button className="iconbtn" aria-pressed={table} onClick={() => setTable((t) => !t)}>{table ? t("Chart") : t("Table")}</button>
    </div>
  );

  if (n === 0 || max === 0) {
    return (
      <div>
        {head}
        <div className="chart-empty">{emptyText ?? t("No clicks in this period")}</div>
      </div>
    );
  }

  if (table) {
    return (
      <div>
        {head}
        <div className="table-wrap chart-table" dir="ltr">
          <table className="links">
            <thead>
              <tr><th>{series.some((s) => s.compare) ? t("Period") : ""}</th>{series.map((s) => <th key={s.id}>{s.label}</th>)}</tr>
            </thead>
            <tbody>
              {labels.map((l, i) => (
                <tr key={l}>
                  <td className="mono">{l}</td>
                  {series.map((s) => (
                    <td key={s.id} className="tnum" title={s.pointLabels?.[i]}>{fmt(s.values[i] ?? 0)}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    );
  }

  const grid = [];
  for (let v = 0; v <= top; v += step) grid.push(v);

  // bars: the group fills 80% of the band, 2px gaps between bars of a group
  const k = series.length;
  const groupW = Math.max(2, band * 0.8);
  const barW = Math.max(1, (groupW - (k - 1) * 2) / k);
  const barPath = (cx: number, v: number) => {
    const h = Math.max(0, padT + plotH - y(v));
    if (h <= 0) return "";
    const r = Math.min(4, barW / 2, h);
    const x0 = cx - barW / 2, x1 = cx + barW / 2, yb = padT + plotH, yt = yb - h;
    return `M${x0},${yb}V${yt + r}Q${x0},${yt} ${x0 + r},${yt}H${x1 - r}Q${x1},${yt} ${x1},${yt + r}V${yb}Z`;
  };
  const linePath = (vals: number[]) => vals.map((v, i) => `${i ? "L" : "M"}${x(i).toFixed(1)},${y(v).toFixed(1)}`).join("");
  const main = series.find((s) => !s.compare);

  function onMove(e: React.PointerEvent<SVGRectElement>) {
    const box = e.currentTarget.getBoundingClientRect();
    const px = e.clientX - box.left;
    const i = kind === "bar" ? Math.floor(px / band) : Math.round(n <= 1 ? 0 : (px / plotW) * (n - 1));
    setHover(Math.max(0, Math.min(n - 1, i)));
  }

  const hx = hover !== null ? x(hover) : 0;
  const tipLeft = hover !== null && hx > width * 0.6;

  return (
    <div>
      {head}
      <div className="svgchart" ref={wrapRef} dir="ltr" style={{ height }}>
        <svg width={width} height={height} role="img"
          aria-label={t("{series}: {unit} over {count} points; use the Table button for values", { series: series.map((s) => s.label).join(", "), unit: unitText, count: n })}>
          {grid.map((v) => (
            <g key={v}>
              <line x1={padL} x2={width - padR} y1={y(v)} y2={y(v)} className="grid" />
              <text x={padL - 6} y={y(v)} className="axis" textAnchor="end" dominantBaseline="middle">{short(v)}</text>
            </g>
          ))}
          {ticks?.map((t, i) => t !== undefined && (
            <text key={i} x={x(i)} y={height - 6} className="axis" textAnchor="middle">{t}</text>
          ))}

          {kind === "line" && main && series.length === 1 && (
            <path d={`${linePath(main.values)}L${x(n - 1)},${padT + plotH}L${x(0)},${padT + plotH}Z`} fill={color(main)} opacity={0.1} />
          )}
          {stacked
            ? series.map((s, j) => {
                const upper = cum[j];
                const lower = j > 0 ? cum[j - 1] : labels.map(() => 0);
                const back = lower.map((_, i) => lower.length - 1 - i).map((i) => `L${x(i).toFixed(1)},${y(lower[i]).toFixed(1)}`).join("");
                return (
                  <g key={s.id}>
                    <path d={`${linePath(upper)}${back}Z`} fill={color(s)} opacity={s.slot === 0 ? 0.35 : 0.55} />
                    <path d={linePath(upper)} fill="none" stroke={color(s)} strokeWidth={1.5} strokeLinejoin="round" />
                  </g>
                );
              })
            : kind === "line"
            ? series.map((s) => (
                <path key={s.id} d={linePath(s.values)} fill="none" stroke={color(s)} strokeWidth={2} strokeLinejoin="round"
                  strokeLinecap="round" strokeDasharray={dashed(s) ? "5 4" : undefined} opacity={s.compare ? 0.6 : 1} />
              ))
            : labels.map((_, i) =>
                series.map((s, j) => (
                  <path key={`${i}-${s.id}`} d={barPath(xBand(i) - groupW / 2 + barW / 2 + j * (barW + 2), s.values[i] ?? 0)}
                    fill={color(s)} opacity={s.compare ? 0.35 : hover === null || hover === i ? 1 : 0.75} />
                )),
              )}
          <line x1={padL} x2={width - padR} y1={padT + plotH} y2={padT + plotH} className="baseline" />

          {hover !== null && kind !== "bar" && (
            <g pointerEvents="none">
              <line x1={hx} x2={hx} y1={padT} y2={padT + plotH} className="crosshair" />
              {series.map((s, j) => (
                <circle key={s.id} cx={hx} cy={y(stacked ? cum[j][hover] : s.values[hover] ?? 0)} r={4} fill={color(s)} stroke="var(--surface)" strokeWidth={2} />
              ))}
            </g>
          )}
          <rect x={padL} y={padT} width={plotW} height={plotH} fill="transparent"
            onPointerMove={onMove} onPointerLeave={() => setHover(null)} />
        </svg>
        {hover !== null && (
          <div className="chart-tip" dir={dir()} style={{ left: tipLeft ? undefined : hx + 12, right: tipLeft ? width - hx + 12 : undefined }}>
            <div className="chart-tip-head">
              {labels[hover]}
              {/* with a comparison, the x labels are the current period's: say so (compare rows carry their own) */}
              {series.some((s) => s.compare && s.pointLabels) && <span className="muted"> · {t("this period")}</span>}
            </div>
            {series.map((s) => (
              <div key={s.id} className="chart-tip-row">
                <span className="chart-tip-swatch" style={{ background: color(s), opacity: s.compare ? 0.6 : 1 }} />
                <span className="chart-tip-label">{s.compare && s.pointLabels ? `${s.label} · ${s.pointLabels[hover]}` : s.label}</span>
                <span className="tnum">{fmt(s.values[hover] ?? 0)}</span>
              </div>
            ))}
            {stacked && (
              <div className="chart-tip-row">
                <span className="chart-tip-swatch" style={{ background: "transparent" }} />
                <span className="chart-tip-label"><strong>{t("Total")}</strong></span>
                <span className="tnum"><strong>{fmt(cum[cum.length - 1]?.[hover] ?? 0)}</strong></span>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}

export interface RankedRow {
  key: string;
  label: ReactNode;
  value: number;
  prev?: number;
  title?: string;
}

/**
 * Ranked horizontal bars with an optional comparison: a thin marker where the previous value was and
 * a change chip. `total` turns values into shares.
 */
export function RankedCompare({ rows, top = 10, emptyText, total, onPick, picked }: {
  rows: RankedRow[];
  top?: number;
  emptyText?: string;
  total?: number;
  /** makes each row's label a button (e.g. a drill-down filter); picked rows are shown pressed */
  onPick?: (key: string) => void;
  picked?: (key: string) => boolean;
}) {
  // "(other)" sums the long tail past the top values (and, for referrers, hosts that couldn't be read): as a
  // filter it would match only the latter, so it isn't offered as one
  const pickable = (key: string) => key !== "(other)";
  const [all, setAll] = useState(false);
  if (rows.length === 0) return <div className="chart-empty">{emptyText ?? t("No data in this period")}</div>;
  const sorted = [...rows].sort((a, b) => b.value - a.value);
  const shown = all ? sorted : sorted.slice(0, top);
  const max = Math.max(1, ...shown.map((r) => Math.max(r.value, r.prev ?? 0)));
  return (
    <div className="hbars">
      {shown.map((r) => (
        <div className="hbar hbar-cmp" key={r.key} title={r.title}>
          {onPick && pickable(r.key) ? (
            <button type="button" className={"hbar-label hbar-pick" + (picked?.(r.key) ? " on" : "")} aria-pressed={!!picked?.(r.key)}
              title={picked?.(r.key) ? t("Remove this filter") : t("Show only this")} onClick={() => onPick(r.key)}>
              {r.label}
            </button>
          ) : (
            <span className="hbar-label">{r.label}</span>
          )}
          <span className="hbar-track">
            <span className="hbar-fill" style={{ width: `${(r.value / max) * 100}%` }} />
            {r.prev !== undefined && r.prev > 0 && (
              <span className="hbar-prev" style={{ insetInlineStart: `calc(${(r.prev / max) * 100}% - 1px)` }} title={t("previous: {value}", { value: r.prev })} />
            )}
          </span>
          <span className="hbar-value tnum">
            {fmtNum(r.value)}
            {total ? <span className="muted"> · {fmtNum(Math.round((r.value / total) * 100) / 100, { style: "percent" })}</span> : null}
          </span>
          <DeltaChip cur={r.value} prev={r.prev} />
        </div>
      ))}
      {sorted.length > top && (
        <button className="linkbtn" onClick={() => setAll((a) => !a)}>
          {all ? t("Show fewer") : t("Show all {count}", { count: sorted.length })}
        </button>
      )}
    </div>
  );
}

/** The fewer → more legend of the single-hue heat scale (heat-1..heat-5), shared by the heatmap and the map. */
export function HeatLegend() {
  return (
    <span className="heat-legend" aria-hidden="true">
      <span className="muted">{t("fewer")}</span>
      {[1, 2, 3, 4, 5].map((k) => <span key={k} className={`heat-cell heat-${k}`} />)}
      <span className="muted">{t("more")}</span>
    </span>
  );
}

/**
 * A weekday × hour grid (rows × 24 columns) on a single-hue sequential scale, with a hover tooltip, row and
 * hour labels, a scale legend and a table view. `rows` are the row labels, `cells[r][h]` the values.
 */
export function Heatmap({ rows, cells, unit, emptyText, hint, step }: {
  rows: string[];
  cells: number[][];
  unit?: string;
  emptyText?: string;
  /** the readout's text before a cell is pointed at */
  hint?: string;
  /** a value's colour step 0..5 (0 = none) */
  step: (n: number, max: number) => number;
}) {
  const [table, setTable] = useState(false);
  const [hover, setHover] = useState<[number, number] | null>(null);
  const max = Math.max(0, ...cells.flat());
  const unitText = unit ?? t("clicks");
  const hourLabel = (h: number) => `${String(h).padStart(2, "0")}:00`;
  const head = (
    <div className="chart-tools">
      {max > 0 && (
        <HeatLegend />
      )}
      <span style={{ flex: 1 }} />
      <button className="iconbtn" aria-pressed={table} onClick={() => setTable((x) => !x)}>{table ? t("Chart") : t("Table")}</button>
    </div>
  );
  if (max === 0) {
    return (
      <div>
        {head}
        <div className="chart-empty">{emptyText ?? t("No clicks in this period")}</div>
      </div>
    );
  }
  if (table) {
    return (
      <div>
        {head}
        <div className="table-wrap chart-table" dir="ltr">
          <table className="links">
            <thead>
              <tr><th>{t("Hour")}</th>{rows.map((r) => <th key={r}>{r}</th>)}</tr>
            </thead>
            <tbody>
              {Array.from({ length: 24 }, (_, h) => (
                <tr key={h}>
                  <td className="mono">{hourLabel(h)}</td>
                  {rows.map((r, i) => <td key={r} className="tnum">{fmt(cells[i]?.[h] ?? 0)}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    );
  }
  return (
    <div>
      {head}
      {/* hours run left to right in every language, like the other time axes */}
      <div className="heat" dir="ltr" role="img"
        aria-label={t("{unit} by weekday and hour; use the Table button for values", { unit: unitText })}
        onPointerLeave={() => setHover(null)}>
        {rows.map((r, i) => (
          <div className="heat-row" key={r}>
            <span className="heat-day" dir={dir()}>{r}</span>
            {Array.from({ length: 24 }, (_, h) => {
              const n = cells[i]?.[h] ?? 0;
              const on = hover?.[0] === i && hover?.[1] === h;
              return (
                <span key={h} className={`heat-cell heat-${step(n, max)}` + (on ? " hover" : "")}
                  onPointerEnter={() => setHover([i, h])} title={`${r} ${hourLabel(h)}: ${fmt(n)}`} />
              );
            })}
          </div>
        ))}
        <div className="heat-row heat-hours" aria-hidden="true">
          <span className="heat-day" />
          {Array.from({ length: 24 }, (_, h) => <span key={h} className="heat-hour">{h % 3 === 0 ? String(h).padStart(2, "0") : ""}</span>)}
        </div>
      </div>
      {/* the hovered cell's readout, under the grid (a floating tip would be clipped by the scroll box) */}
      <div className="heat-readout" dir={dir()} aria-live="polite">
        {hover ? (
          <>
            <span className={`heat-cell heat-${step(cells[hover[0]][hover[1]], max)}`} />
            <span>{rows[hover[0]]} · <span dir="ltr">{hourLabel(hover[1])}–{hourLabel((hover[1] + 1) % 24)}</span></span>
            <span className="tnum">{fmt(cells[hover[0]][hover[1]])} {unitText}</span>
          </>
        ) : (
          <span className="muted">{hint ?? t("Point at a cell to see its clicks")}</span>
        )}
      </div>
    </div>
  );
}
