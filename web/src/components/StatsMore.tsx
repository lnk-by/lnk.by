import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { DecayStats, LiveStats, StatsSummary, SummaryParams } from "../api/types";
import { Heatmap, SeriesChart, type Series } from "./svgcharts";
import { countryName, flagEmoji } from "./CountryBreakdown";
import { cityText, parseCity } from "../lib/cities";
import { FILTER_DIMS, encodeFilters, filtersKey, toggleFilter, type FilterDim, type StatsFilters } from "../lib/statsFilters";
import { heatStep, rowDays, weekHourGrid, weekStartFor } from "../lib/heatmap";
import { cumulativeShare, halfLife } from "../lib/decay";
import { points, type Granularity, type Range } from "../lib/period";
import { fmtNum, language, t } from "../lib/i18n";

// The newer analytics of the dashboard (docs/ANALYTICS.md, "More analytics"): drill-down filter chips, any
// breakdown over time, the weekday × hour heatmap, the live view and link decay. Each takes the dashboard's
// scope and filters; StatsDashboard places them.

type Scope = Omit<SummaryParams, "from" | "to" | "tz">;

// ---- value labels, shared with the breakdown panels ----

export const sourceLabel = (k: string) => (k === "qr" ? t("QR scans") : k === "link" ? t("Link clicks") : k);
export const special = (v: string) =>
  v === "(direct)" ? t("Direct / none") : v === "(other)" ? t("Other") : v === "(unknown)" ? t("Unregistered code") : v;
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
// device classes are UI words; OS and browser names are product names (kept, but cased)
export const techLabel = (k: string) => {
  switch (k) {
    case "mobile":
      return t("Mobile");
    case "tablet":
      return t("Tablet");
    case "desktop":
      return t("Desktop");
    case "other":
    case "(other)":
      return t("Other");
    case "ios":
      return "iOS";
    case "macos":
      return "macOS";
    case "ie":
      return "Internet Explorer";
    case "chromeos":
      return "ChromeOS";
    default:
      return cap(k);
  }
};

/** A dimension's name in the UI. */
export function filterDimName(d: FilterDim): string {
  switch (d) {
    case "referrer":
      return t("Referrer");
    case "source":
      return t("Link or QR");
    case "qr":
      return t("QR code");
    case "country":
      return t("Country");
    case "city":
      return t("City");
    case "device":
      return t("Device");
    case "os":
      return t("OS");
    case "browser":
      return t("Browser");
    default:
      return d; // ref and utm_*: the link parameter's own name
  }
}

/** A dimension value as text (QR refs by the code's name when known). */
export function dimValueText(d: FilterDim, v: string, codeNames: Record<string, string> = {}): string {
  if (v === "(other)") return t("Other");
  switch (d) {
    case "source":
      return sourceLabel(v);
    case "qr":
      return codeNames[v] ?? special(v);
    case "country":
      return countryName(v);
    case "city":
      return cityText(v);
    case "device":
    case "os":
    case "browser":
      return techLabel(v);
    default:
      return special(v);
  }
}

// ---- filter chips ----

/** The active drill-down filters as removable chips (one per value; values of one dimension are ORed). */
export function FilterBar({ filters, onChange, codeNames }: { filters: StatsFilters; onChange: (f: StatsFilters) => void; codeNames?: Record<string, string> }) {
  const pairs = encodeFilters(filters);
  if (pairs.length === 0) return null;
  return (
    <div className="filter-bar" role="group" aria-label={t("Filters")}>
      <span className="muted">{t("Showing only")}</span>
      {FILTER_DIMS.filter((d) => filters[d]?.length).map((d, i) => (
        <span key={d} style={{ display: "contents" }}>
          {i > 0 && <span className="muted">{t("and")}</span>}
          {filters[d]!.map((v, j) => (
            <span key={v} style={{ display: "contents" }}>
              {j > 0 && <span className="muted">{t("or")}</span>}
              <span className="filter-chip">
                <span className="filter-dim">{filterDimName(d)}:</span>
                <bdi>{d === "country" ? `${flagEmoji(v)} ` : d === "city" ? `${flagEmoji(parseCity(v).country)} ` : ""}{dimValueText(d, v, codeNames)}</bdi>
                <button type="button" onClick={() => onChange(toggleFilter(filters, d, v))}
                  aria-label={t("Remove filter {name}", { name: `${filterDimName(d)}: ${dimValueText(d, v, codeNames)}` })}>×</button>
              </span>
            </span>
          ))}
        </span>
      ))}
      <button type="button" className="linkbtn" onClick={() => onChange({})}>{t("Clear filters")}</button>
    </div>
  );
}

// ---- any breakdown over time ----

const TREND_TOP = 5;
const TREND_STACK_KEY = "lnk.trend.stacked";

/** The top values of one dimension over the range, as lines (the rest as a dashed grey "Other"). */
export function TrendCard({ scope, filters, range, tz, gran, enabled, cityStats, codeNames, card }: {
  scope: Scope;
  filters: StatsFilters;
  range: Range;
  tz: string;
  gran: Granularity;
  enabled: boolean;
  /** the plan shows cities (cityStats): only then is City offered */
  cityStats: boolean;
  codeNames: Record<string, string>;
  card: (title: string, sub: ReactNode, tools: ReactNode, body: ReactNode) => ReactNode;
}) {
  const [dim, setDim] = useState<FilterDim>("country");
  const dims = FILTER_DIMS.filter((d) => d !== "city" || cityStats);
  // lines compare the values; stacked areas show how they add up to the total (remembered on this device)
  const [stack, setStack] = useState(() => localStorage.getItem(TREND_STACK_KEY) === "1");
  const pickStack = (on: boolean) => {
    setStack(on);
    localStorage.setItem(TREND_STACK_KEY, on ? "1" : "0");
  };
  const [sum, setSum] = useState<StatsSummary | null>(null);
  const [error, setError] = useState<string | null>(null);
  const seq = useRef(0);
  const scopeKey = JSON.stringify(scope);
  const fKey = filtersKey(filters);
  useEffect(() => {
    if (!enabled) return;
    const n = ++seq.current;
    setError(null);
    api
      .statsSummary({ ...scope, filters, tz, ...range, top: 1, series: dim, seriesTop: TREND_TOP })
      .then((s) => n === seq.current && setSum(s))
      .catch((e) => n === seq.current && setError(e instanceof Error ? e.message : t("Couldn't load statistics.")));
  }, [enabled, scopeKey, fKey, range.from, range.to, tz, dim]);

  const chart = useMemo(() => {
    const s = sum?.series;
    const p = points(range, gran);
    if (!s || s.dim !== dim) return { labels: p.labels, ticks: p.ticks, series: [] as Series[] };
    let slot = 0;
    const series: Series[] = s.values.map((v): Series => ({
      id: v,
      label: dimValueText(dim, v, codeNames),
      slot: v === "(other)" ? 0 : ++slot,
      values: points(range, gran, s.byDay[v], s.byHourDate?.[v]).values,
    }));
    return { labels: p.labels, ticks: p.ticks, series };
  }, [sum, range, gran, dim, codeNames]);

  const tools = (
    <>
      <select className="dim-select" aria-label={t("Breakdown")} value={dim} onChange={(e) => setDim(e.target.value as FilterDim)}>
        {dims.map((d) => <option key={d} value={d}>{filterDimName(d)}</option>)}
      </select>
      <select className="dim-select" aria-label={t("Chart style")} value={stack ? "stacked" : "lines"} onChange={(e) => pickStack(e.target.value === "stacked")}>
        <option value="lines">{t("Lines")}</option>
        <option value="stacked">{t("Stacked")}</option>
      </select>
    </>
  );
  return card(
    t("Breakdown over time"),
    <>{t("top {n} values", { n: TREND_TOP })} · {gran === "hour" ? t("per hour") : gran === "day" ? t("per day") : t("per week")}</>,
    tools,
    <>
      {error && <div className="err">{error}</div>}
      {/* stacked: "Other" at the bottom, so the named values sit on top of the remainder */}
      <SeriesChart labels={chart.labels} ticks={chart.ticks} height={220} kind={stack ? "stacked" : "line"}
        series={stack ? [...chart.series.filter((x) => x.slot === 0), ...chart.series.filter((x) => x.slot !== 0)] : chart.series} />
    </>,
  );
}

// ---- weekday × hour ----

/** Day names for the rows, in the UI language, from the week start. */
function dayNames(start: 0 | 1): string[] {
  const fmt = new Intl.DateTimeFormat(language(), { weekday: "short", timeZone: "UTC" });
  // 2026-12-27 is a Sunday
  return rowDays(start).map((d) => fmt.format(new Date(Date.UTC(2026, 11, 27 + d))));
}

/** The week start for the viewer: the browser's region when it speaks the UI language, else the language's. */
function viewerWeekStart(): 0 | 1 {
  const nav = typeof navigator !== "undefined" ? navigator.language : "";
  return weekStartFor(nav && nav.split("-")[0] === language() ? nav : language());
}

export function WeekHourHeatmap({ byHourDate, unit, emptyText, hint }: { byHourDate?: Record<string, number[]>; unit?: string; emptyText?: string; hint?: string }) {
  const start = viewerWeekStart();
  const cells = useMemo(() => weekHourGrid(byHourDate, start), [byHourDate, start]);
  return <Heatmap rows={dayNames(start)} cells={cells} step={heatStep} unit={unit} emptyText={emptyText} hint={hint} />;
}

// ---- live view ----

const LIVE_POLL_MS = 20_000;

/**
 * The scope's clicks of the last hour, refreshed every 20 s while the page is visible (paused when hidden,
 * refreshed at once when it shows again). null until the first answer.
 */
export function useLive(scope: Scope, filters: StatsFilters, enabled: boolean): { live: LiveStats | null; paused: boolean } {
  const [live, setLive] = useState<LiveStats | null>(null);
  const [paused, setPaused] = useState(typeof document !== "undefined" && document.hidden);
  const scopeKey = JSON.stringify(scope);
  const fKey = filtersKey(filters);
  useEffect(() => {
    setLive(null);
    if (!enabled) return;
    let alive = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const tick = () => {
      clearTimeout(timer);
      if (document.hidden) {
        setPaused(true);
        return;
      }
      setPaused(false);
      api
        .statsLive({ ...scope, filters })
        .then((l) => alive && setLive(l))
        .catch(() => {}) // a missed refresh keeps the last numbers; the next one retries
        .finally(() => {
          if (alive && !document.hidden) timer = setTimeout(tick, LIVE_POLL_MS);
        });
    };
    const onVis = () => tick();
    document.addEventListener("visibilitychange", onVis);
    tick();
    return () => {
      alive = false;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVis);
    };
  }, [enabled, scopeKey, fKey]);
  return { live, paused };
}

/** The live per-minute bars. */
export function LiveChart({ live, tz }: { live: LiveStats | null; tz: string }) {
  const { labels, ticks } = useMemo(() => {
    const from = live ? Date.parse(live.from) : Date.now() - 59 * 60_000;
    let fmt: Intl.DateTimeFormat;
    try {
      fmt = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hour12: false, timeZone: tz });
    } catch {
      fmt = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hour12: false });
    }
    const labels = Array.from({ length: 60 }, (_, i) => fmt.format(new Date(from + i * 60_000)));
    return { labels, ticks: labels.map((l, i) => (i % 10 === 0 || i === 59 ? l : undefined)) };
  }, [live, tz]);
  return (
    <SeriesChart labels={labels} ticks={ticks} kind="bar" height={140}
      series={[{ id: "live", label: t("Clicks per minute"), values: live?.minutes ?? new Array(60).fill(0) }]}
      emptyText={live ? t("No clicks in the last hour") : t("Loading…")} />
  );
}

// ---- link decay ----

const DECAY_DAYS = 90;

/** Clicks by the age of their link, with the half-life. */
export function DecayCard({ scope, filters, range, tz, enabled, single, card }: {
  scope: Scope;
  filters: StatsFilters;
  range: Range;
  tz: string;
  enabled: boolean;
  single: boolean;
  card: (title: string, sub: ReactNode, tools: ReactNode, body: ReactNode) => ReactNode;
}) {
  const [d, setD] = useState<DecayStats | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [view, setView] = useState<"daily" | "cumulative">("daily");
  // "created" (default): each link from its first day, whatever the page's period; "range": the period's clicks
  const [mode, setMode] = useState<"created" | "range">("created");
  const seq = useRef(0);
  const scopeKey = JSON.stringify(scope);
  const fKey = filtersKey(filters);
  useEffect(() => {
    if (!enabled) return;
    const n = ++seq.current;
    setError(null);
    api
      .statsDecay({ ...scope, filters, tz, ...range, maxAge: DECAY_DAYS, since: mode === "created" ? "created" : undefined })
      .then((x) => n === seq.current && setD(x))
      .catch((e) => n === seq.current && setError(e instanceof Error ? e.message : t("Couldn't load statistics.")));
  }, [enabled, scopeKey, fKey, range.from, range.to, tz, mode]);

  const byAge = d?.byAge ?? new Array(DECAY_DAYS + 1).fill(0);
  const half = halfLife(byAge);
  const labels = byAge.map((_, a) => t("Day {n}", { n: a }));
  const ticks = byAge.map((_, a) => (a % 15 === 0 ? String(a) : undefined));
  const cumulative = view === "cumulative";
  const values = cumulative ? cumulativeShare(byAge).map((x) => Math.round(x * 100)) : byAge;
  const tools = (
    <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
      <div className="seg" role="group" aria-label={t("Which clicks")}>
        <button type="button" aria-pressed={mode === "created"} onClick={() => setMode("created")}>{t("Since creation")}</button>
        <button type="button" aria-pressed={mode === "range"} onClick={() => setMode("range")}>{t("Selected period")}</button>
      </div>
      <div className="seg" role="group" aria-label={t("Show")}>
        <button type="button" aria-pressed={!cumulative} onClick={() => setView("daily")}>{t("Per day")}</button>
        <button type="button" aria-pressed={cumulative} onClick={() => setView("cumulative")}>{t("Cumulative %")}</button>
      </div>
    </div>
  );
  return card(
    t("Link decay"),
    single ? t("clicks by days since the link was created") : t("clicks by days since each link was created, all links together"),
    tools,
    <>
      {error && <div className="err">{error}</div>}
      <SeriesChart labels={labels} ticks={ticks} height={200} unit={cumulative ? "%" : undefined}
        series={[{ id: "decay", label: cumulative ? t("Share of clicks so far (%)") : t("Clicks"), values }]} />
      <div className="muted" style={{ fontSize: 12.5, marginTop: 6, display: "grid", gap: 2 }}>
        {half !== null && (
          <span>
            <strong>{t("Half-life")}:</strong>{" "}
            {half === 0 ? t("half of these clicks came on the day the link was created") : t("half of these clicks came within {n} days of the link's creation", { n: half + 1 })}
          </span>
        )}
        {d && d.older > 0 && <span>{t("{n} clicks on links older than {days} days are not in the chart.", { n: fmtNum(d.older), days: d.maxAge })}</span>}
        {mode === "created" ? (
          <>
            <span>
              {d?.historyFrom
                ? t("Links created since {date} (your plan's history), each counted from its first day.", { date: d.historyFrom })
                : t("Links created in the last year, each counted from its first day; the period selected above doesn't apply.")}
            </span>
            {d && d.young > 0 && !single && (
              <span>{t("{n} of these links are younger than {days} days: they count in the early days only, so the curve may fall faster than it will.", { n: fmtNum(d.young), days: d.maxAge })}</span>
            )}
          </>
        ) : (
          <span>{t("Counts the clicks of the selected period only: choose a period that covers the links' first days for a full curve.")}</span>
        )}
      </div>
    </>,
  );
}
