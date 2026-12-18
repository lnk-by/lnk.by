import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { StatsSummary, SummaryParams } from "../api/types";
import { Gated } from "./Gated";
import { WorldMap } from "./WorldMap";
import { countryName, flagEmoji } from "./CountryBreakdown";
import { DeltaChip, RankedCompare, SeriesChart, type RankedRow, type Series } from "./svgcharts";
import {
  PRESETS, compareRange, granularityOf, hourOfDay, localZone, points, presetRange, todayIn,
  type CompareMode, type Range,
} from "../lib/period";

// The analytics dashboard for one scope (the org, a campaign, some links, or the whole platform): one
// date range and time zone for the page, an optional comparison period, tiles with change, clicks over
// time, hour of day, and range-aware breakdowns. With `items`, the time charts show each item as its own
// series instead (compare links / campaigns side by side). Data: GET /stats/summary.

/** The scope of a summary, without the range (which the dashboard owns). */
export type Scope = Omit<SummaryParams, "from" | "to" | "tz">;

export interface CompareItem {
  id: string;
  label: string;
  scope: Scope;
}

interface View {
  preset: string; // a PRESETS id, or "custom"
  range: Range;
  compare: CompareMode;
  compareFrom?: string;
  utc: boolean;
}

const VIEW_KEY = "lnkby.analytics.view";

function loadView(): View {
  const tz = localZone();
  const def: View = { preset: "30d", range: presetRange(PRESETS[2], tz), compare: "previous", utc: false };
  try {
    const v = JSON.parse(localStorage.getItem(VIEW_KEY) ?? "") as View;
    // a preset follows today; a custom range is kept as chosen
    const p = PRESETS.find((x) => x.id === v.preset);
    return { ...def, ...v, range: p ? presetRange(p, v.utc ? "UTC" : tz) : v.range };
  } catch {
    return def;
  }
}

const SOURCE_LABEL: Record<string, string> = { qr: "QR scans", link: "Link clicks" };
const special = (v: string) =>
  v === "(direct)" ? "Direct / none" : v === "(other)" ? "Other" : v === "(unknown)" ? "Unregistered code" : v;
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

function rowsOf(cur?: Record<string, number>, prev?: Record<string, number> | null, label: (k: string) => ReactNode = special): RankedRow[] {
  const keys = new Set([...Object.keys(cur ?? {}), ...Object.keys(prev ?? {})]);
  return [...keys]
    .map((k) => ({ key: k, label: label(k), value: cur?.[k] ?? 0, prev: prev ? (prev[k] ?? 0) : undefined, title: k }))
    .filter((r) => r.value > 0 || (r.prev ?? 0) > 0);
}

const sum = (m?: Record<string, number>) => Object.values(m ?? {}).reduce((a, b) => a + b, 0);

/** A segmented toggle. */
function Seg<T extends string>({ value, options, onChange, label }: { value: T; options: [T, string][]; onChange: (v: T) => void; label: string }) {
  return (
    <div className="seg" role="group" aria-label={label}>
      {options.map(([v, l]) => (
        <button key={v} type="button" aria-pressed={v === value} onClick={() => onChange(v)}>{l}</button>
      ))}
    </div>
  );
}

function Card({ title, sub, children, tools }: { title: string; sub?: ReactNode; children: ReactNode; tools?: ReactNode }) {
  return (
    <div className="card pad">
      <div className="chart-head">
        <h2>{title}</h2>
        {sub && <span className="muted">{sub}</span>}
        {tools && <span style={{ marginLeft: "auto" }}>{tools}</span>}
      </div>
      {children}
    </div>
  );
}

export function StatsDashboard({
  scope,
  level,
  items,
  onSummary,
  extraTiles,
}: {
  scope: Scope;
  level: number;
  items?: CompareItem[];
  /** called with each loaded summary of the main scope (e.g. per-link clicks for a table) */
  onSummary?: (s: StatsSummary | null) => void;
  extraTiles?: ReactNode;
}) {
  const [view, setView] = useState<View>(loadView);
  const tz = view.utc ? "UTC" : localZone();
  const range = view.range;
  const cmpRange = compareRange(range, view.compare, view.compareFrom);
  const multi = (items?.length ?? 0) >= 2;

  const [cur, setCur] = useState<StatsSummary | null>(null);
  const [prev, setPrev] = useState<StatsSummary | null>(null);
  const [itemSums, setItemSums] = useState<StatsSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const seq = useRef(0);

  useEffect(() => {
    localStorage.setItem(VIEW_KEY, JSON.stringify(view));
  }, [view]);

  const scopeKey = JSON.stringify(scope);
  const itemsKey = JSON.stringify(items ?? []);
  const cmpKey = cmpRange ? `${cmpRange.from}/${cmpRange.to}` : "";
  const onSummaryRef = useRef(onSummary);
  onSummaryRef.current = onSummary;

  useEffect(() => {
    const n = ++seq.current;
    setLoading(true);
    setError(null);
    const base = { ...scope, tz, top: scope.top ?? 1000 };
    const reqs: Promise<unknown>[] = [
      api.statsSummary({ ...base, ...range }),
      cmpRange && !multi ? api.statsSummary({ ...base, ...cmpRange, top: 1 }) : Promise.resolve(null),
      multi ? Promise.all(items!.map((it) => api.statsSummary({ ...it.scope, tz, ...range, top: 1 }))) : Promise.resolve([]),
    ];
    Promise.all(reqs)
      .then(([c, p, its]) => {
        if (n !== seq.current) return;
        setCur(c as StatsSummary);
        setPrev(p as StatsSummary | null);
        setItemSums(its as StatsSummary[]);
        onSummaryRef.current?.(c as StatsSummary);
      })
      .catch((e) => {
        if (n !== seq.current) return;
        setError(e instanceof Error ? e.message : "Couldn't load statistics.");
        onSummaryRef.current?.(null);
      })
      .finally(() => {
        if (n === seq.current) setLoading(false);
      });
    // keyed by value (scopeKey, itemsKey, cmpKey), not by object identity
  }, [scopeKey, itemsKey, range.from, range.to, cmpKey, tz, multi]);

  const gran = granularityOf(range);
  const timeChart = useMemo(() => {
    if (!cur) return null;
    const p = points(range, gran, cur.byDay, cur.byHourDate);
    const series: Series[] = [];
    if (multi) {
      itemSums.forEach((s, i) => {
        series.push({ id: items![i].id, label: items![i].label, slot: i + 1, values: points(range, gran, s.byDay, s.byHourDate).values });
      });
    } else {
      series.push({ id: "cur", label: cmpRange ? "This period" : "Clicks", values: p.values });
      if (cmpRange && prev) {
        const q = points(cmpRange, gran, prev.byDay, prev.byHourDate);
        series.push({ id: "prev", label: view.compare === "year" ? "A year earlier" : "Compared period", values: q.values, pointLabels: q.labels, compare: true });
      }
    }
    return { labels: p.labels, ticks: p.ticks, series };
  }, [cur, prev, itemSums, range, gran, multi, items, cmpRange, view.compare]);

  const hourChart = useMemo(() => {
    if (!cur) return null;
    const labels = Array.from({ length: 24 }, (_, h) => `${String(h).padStart(2, "0")}:00`);
    const ticks = labels.map((l, h) => (h % 3 === 0 ? l.slice(0, 2) : undefined));
    const series: Series[] = multi
      ? itemSums.map((s, i) => ({ id: items![i].id, label: items![i].label, slot: i + 1, values: hourOfDay(s.byHour) }))
      : [
          { id: "cur", label: cmpRange ? "This period" : "Clicks", values: hourOfDay(cur.byHour) },
          ...(cmpRange && prev ? [{ id: "prev", label: "Compared period", values: hourOfDay(prev.byHour), compare: true }] : []),
        ];
    return { labels, ticks, series };
  }, [cur, prev, itemSums, multi, items, cmpRange]);

  const [tagDim, setTagDim] = useState<"ref" | "utm_source" | "utm_medium" | "utm_campaign">("ref");
  const [techDim, setTechDim] = useState<"device" | "os" | "browser">("device");

  const setRange = (r: Range, preset = "custom") => setView((v) => ({ ...v, range: r, preset }));
  const today = todayIn(tz);
  const dims = cur?.dims;
  const pdims = cmpRange && !multi ? (prev?.dims ?? {}) : null;
  const qrScans = dims?.source?.qr ?? 0;
  const dimsLate = cur?.dimsSince && cur.dimsSince > (cur.from ?? range.from);
  // the map only plots resolved countries; with none (e.g. all UNKNOWN) it is left out
  const mapped = dims?.country && Object.keys(dims.country).some((c) => /^[A-Z]{2}$/.test(c)) ? dims.country : null;
  const cmpTitle = cmpRange ? `${cmpRange.from} → ${cmpRange.to}` : undefined;

  return (
    <>
      <div className="dash-controls">
        <div className="ctl">
          <span>Period</span>
          <Seg
            label="Period"
            value={view.preset}
            options={[...PRESETS.map((p) => [p.id, p.label] as [string, string]), ["custom", "Custom"]]}
            onChange={(id) => {
              const p = PRESETS.find((x) => x.id === id);
              if (p) setRange(presetRange(p, tz), id);
              else setView((v) => ({ ...v, preset: "custom" }));
            }}
          />
        </div>
        {view.preset === "custom" && (
          <>
            <label className="ctl">
              <span>From</span>
              <input type="date" value={range.from} max={range.to} onChange={(e) => e.target.value && setRange({ ...range, from: e.target.value })} />
            </label>
            <label className="ctl">
              <span>To</span>
              <input type="date" value={range.to} min={range.from} max={today} onChange={(e) => e.target.value && setRange({ ...range, to: e.target.value })} />
            </label>
          </>
        )}
        {!multi && (
          <label className="ctl">
            <span>Compare to</span>
            <select value={view.compare} onChange={(e) => setView((v) => ({ ...v, compare: e.target.value as CompareMode }))}>
              <option value="none">Nothing</option>
              <option value="previous">Previous period</option>
              <option value="year">Same period last year</option>
              <option value="custom">Custom period…</option>
            </select>
          </label>
        )}
        {!multi && view.compare === "custom" && (
          <label className="ctl">
            <span>Starting</span>
            <input type="date" value={view.compareFrom ?? ""} max={today} onChange={(e) => setView((v) => ({ ...v, compareFrom: e.target.value || undefined }))} />
          </label>
        )}
        <div className="ctl">
          <span>Time zone</span>
          <Seg
            label="Time zone"
            value={view.utc ? "utc" : "local"}
            options={[["local", `Local (${localZone()})`], ["utc", "UTC"]]}
            onChange={(v) => setView((x) => ({ ...x, utc: v === "utc" }))}
          />
        </div>
        {loading && <span className="spinner" aria-label="Loading" />}
      </div>

      {error && <div className="err">{error}</div>}
      {cur?.historyFrom && (
        <div className="dash-note">Your plan keeps statistics from {cur.historyFrom} on; earlier days are not shown.</div>
      )}
      {multi && <div className="dash-note">Comparing {items!.length} items side by side. Tiles and breakdowns cover all of them together.</div>}

      <div className="tiles">
        <div className="card tile">
          <div className="t-label">Clicks</div>
          <div className="t-num tnum">{(cur?.total ?? 0).toLocaleString()}</div>
          <div className="t-sub">{cmpRange && prev ? <><DeltaChip cur={cur?.total ?? 0} prev={prev.total} title={`${cmpTitle}: ${prev.total.toLocaleString()}`} /> vs {view.compare === "year" ? "last year" : "compared period"}</> : `${range.from} → ${range.to}`}</div>
        </div>
        {level >= 3 && (
          <div className="card tile">
            <div className="t-label">QR scans</div>
            <div className="t-num tnum">{qrScans.toLocaleString()}</div>
            <div className="t-sub">{pdims ? <DeltaChip cur={qrScans} prev={pdims.source?.qr ?? 0} /> : null}</div>
          </div>
        )}
        {scope.keys?.length !== 1 && <div className="card tile">
          <div className="t-label">Links clicked</div>
          <div className="t-num tnum">{(cur?.linkCount ?? 0).toLocaleString()}</div>
          <div className="t-sub">{cmpRange && prev ? <DeltaChip cur={cur?.linkCount ?? 0} prev={prev.linkCount} /> : null}</div>
        </div>}
        <div className="card tile">
          <div className="t-label">Bots filtered out</div>
          <div className="t-num tnum">{(cur?.bots ?? 0).toLocaleString()}</div>
          <div className="t-sub">crawlers and scanners, not counted above</div>
        </div>
        {extraTiles}
      </div>

      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head">
            <h2>Clicks over time</h2>
            <span className="muted">
              per {gran} · {tz}
              {cmpTitle && !multi ? ` · compared with ${cmpTitle}` : ""}
            </span>
          </div>
          {timeChart && <SeriesChart labels={timeChart.labels} ticks={timeChart.ticks} series={timeChart.series} kind={gran === "hour" && !multi ? "bar" : "line"} height={220} />}
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>By hour of day</h2><span className="muted">summed over the period · {tz}</span></div>
          {hourChart && <SeriesChart labels={hourChart.labels} ticks={hourChart.ticks} series={hourChart.series} kind="bar" />}
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <>
          {dimsLate && (
            <div className="dash-note">
              Referrers, sources, devices and countries are recorded from {cur!.dimsSince} on; clicks before that count in the totals only.
              {!view.utc && " Breakdowns are grouped by UTC day, so the period's edges can differ from your time zone by a few hours."}
            </div>
          )}
          <div className="dash-grid">
            <Card title="Referrers" sub="where clicks came from">
              <RankedCompare rows={rowsOf(dims?.referrer, pdims?.referrer)} total={sum(dims?.referrer)} />
            </Card>
            <Card title="QR codes vs links">
              <RankedCompare rows={rowsOf(dims?.source, pdims?.source, (k) => SOURCE_LABEL[k] ?? k)} total={sum(dims?.source)} />
              {dims?.qr && Object.keys(dims.qr).length > 0 && (
                <>
                  <div className="chart-sub" style={{ marginTop: 14 }}>Scans by QR code (ref)</div>
                  <RankedCompare rows={rowsOf(dims.qr, pdims?.qr)} />
                </>
              )}
            </Card>
            <Card
              title="Campaign tags"
              sub={tagDim === "ref" ? "?ref= / ?via= on the link" : `${tagDim} on the link`}
              tools={<Seg label="Tag" value={tagDim} onChange={setTagDim} options={[["ref", "ref"], ["utm_source", "source"], ["utm_medium", "medium"], ["utm_campaign", "campaign"]]} />}
            >
              <RankedCompare rows={rowsOf(dims?.[tagDim], pdims?.[tagDim])} emptyText="No tagged clicks in this period" />
            </Card>
            <Card
              title="Technology"
              tools={<Seg label="Breakdown" value={techDim} onChange={setTechDim} options={[["device", "Device"], ["os", "OS"], ["browser", "Browser"]]} />}
            >
              <RankedCompare rows={rowsOf(dims?.[techDim], pdims?.[techDim], (k) => (k === "ios" ? "iOS" : k === "macos" ? "macOS" : k === "ie" ? "Internet Explorer" : k === "chromeos" ? "ChromeOS" : cap(k)))} total={sum(dims?.[techDim])} />
            </Card>
          </div>
          {mapped && <div style={{ marginBottom: 16 }}><WorldMap byCountry={mapped} /></div>}
          <div className="dash-grid">
            <Card title="Countries">
              <RankedCompare
                rows={rowsOf(dims?.country, pdims?.country, (c) => <>{flagEmoji(c)} {countryName(c)}</>)}
                total={sum(dims?.country)}
                top={12}
              />
            </Card>
          </div>
        </>
      </Gated>
    </>
  );
}
