// API usage analytics (docs/AUDIT.md, "API usage analytics"): what the audit log records — changes made
// through the API (by people in the app, API tokens and support), sign-ins and background jobs — counted like
// the click analytics: totals against the previous period, calls and failures over time, weekday × hour, and
// breakdowns that narrow the page when clicked. Reads (GET) are not in the log, so they are not counted.
// Data: GET /organizations/:id/audit/stats (its admins, within the plan's window) or /audit/stats (platform).
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router-dom";
import { api, ApiError } from "../api/client";
import type { AuditStats } from "../api/types";
import { DeltaChip, RankedCompare, SeriesChart, type RankedRow, type Series } from "./svgcharts";
import { WeekHourHeatmap, techLabel } from "./StatsMore";
import { Seg } from "./StatsDashboard";
import { actionLabel } from "./AuditLog";
import { PRESETS, granularityOf, localZone, points, presetLabel, presetRange, todayIn, type Range } from "../lib/period";
import {
  API_DIMS, apiFiltersFromSearch, apiFiltersKey, encodeApiFilters, failureRate, hasApiFilter, isScriptClient, logFiltersFor,
  rankedRows, toggleApiFilter, withApiFilters, type ApiDim, type ApiFilters, type LogFilters,
} from "../lib/apiUsage";
import { fmtDateTime, fmtNum, t } from "../lib/i18n";

interface View {
  preset: string; // a PRESETS id, or "custom"
  range: Range;
  compare: boolean;
  utc: boolean;
}

const VIEW_KEY = "lnkby.apiusage.view";

function loadView(): View {
  const tz = localZone();
  const def: View = { preset: "30d", range: presetRange(PRESETS[2], tz), compare: true, utc: false };
  try {
    const v = JSON.parse(localStorage.getItem(VIEW_KEY) ?? "") as View;
    const p = PRESETS.find((x) => x.id === v.preset);
    return { ...def, ...v, range: p ? presetRange(p, v.utc ? "UTC" : tz) : v.range };
  } catch {
    return def;
  }
}

/** A dimension's name. */
export function apiDimName(d: ApiDim): string {
  switch (d) {
    case "kind":
      return t("Who (kind)");
    case "token":
      return t("API token");
    case "actor":
      return t("Person or component");
    case "client":
      return t("Client");
    case "route":
      return t("Route");
    case "method":
      return t("Method");
    case "action":
      return t("Action");
    case "object":
      return t("Object type");
    case "result":
      return t("Result");
    case "statusClass":
      return t("Status class");
    case "status":
      return t("HTTP status");
    case "org":
      return t("Organization");
  }
}

const CLIENT_NAMES: Record<string, string> = {
  curl: "curl", wget: "Wget", python: "Python", go: "Go", node: "Node.js", postman: "Postman", insomnia: "Insomnia",
  java: "Java", ruby: "Ruby", php: "PHP", powershell: "PowerShell",
};

/** A dimension value as text. */
export function apiValueText(d: ApiDim, v: string): string {
  if (v === "(other)") return t("Other");
  switch (d) {
    case "kind":
      return ({ user: t("User"), api_token: t("API token"), support: t("lnk.by support"), system: t("System"), anonymous: t("Anonymous") } as Record<string, string>)[v] ?? v;
    case "actor":
      return v === "(support)" ? t("lnk.by support") : v;
    case "action":
      return actionLabel(v);
    case "result":
      return v === "success" ? t("Success") : v === "failure" ? t("Failure") : v;
    case "client":
      return CLIENT_NAMES[v] ?? techLabel(v);
    case "org":
      return v === "(platform)" ? t("Platform (no organization)") : v;
    default:
      return v;
  }
}

// technical values read left to right in every language
const LTR_DIMS = new Set<ApiDim>(["route", "method", "status", "statusClass", "token", "actor", "object"]);

function ValueLabel({ d, v, failures }: { d: ApiDim; v: string; failures?: number }) {
  const text = apiValueText(d, v);
  return (
    <>
      {LTR_DIMS.has(d) && v !== "(other)" && v !== "(support)" ? <bdi dir="ltr">{text}</bdi> : text}
      {d === "client" && isScriptClient(v) && <span className="muted"> · {t("script")}</span>}
      {failures ? <span className="muted"> · {t("{n} failed", { n: fmtNum(failures) })}</span> : null}
    </>
  );
}

function ApiFilterBar({ filters, onChange }: { filters: ApiFilters; onChange: (f: ApiFilters) => void }) {
  if (encodeApiFilters(filters).length === 0) return null;
  return (
    <div className="filter-bar" role="group" aria-label={t("Filters")}>
      <span className="muted">{t("Showing only")}</span>
      {API_DIMS.filter((d) => filters[d]?.length).map((d, i) => (
        <span key={d} style={{ display: "contents" }}>
          {i > 0 && <span className="muted">{t("and")}</span>}
          {filters[d]!.map((v, j) => (
            <span key={v} style={{ display: "contents" }}>
              {j > 0 && <span className="muted">{t("or")}</span>}
              <span className="filter-chip">
                <span className="filter-dim">{apiDimName(d)}:</span>
                <bdi>{apiValueText(d, v)}</bdi>
                <button type="button" onClick={() => onChange(toggleApiFilter(filters, d, v))}
                  aria-label={t("Remove filter {name}", { name: `${apiDimName(d)}: ${apiValueText(d, v)}` })}>×</button>
              </span>
            </span>
          ))}
        </span>
      ))}
      <button type="button" className="linkbtn" onClick={() => onChange({})}>{t("Clear filters")}</button>
    </div>
  );
}

const SERIES_TOP = 5;

export default function ApiUsage({ orgId, onOpenLog }: {
  orgId: string | null;
  /** shows the audit log with these filters (when the log can show the same entries) */
  onOpenLog?: (f: LogFilters) => void;
}) {
  const platform = orgId === null;
  const [view, setView] = useState<View>(loadView);
  const [search, setSearch] = useSearchParams();
  const filters = useMemo(() => apiFiltersFromSearch(search, platform), [search, platform]);
  const fKey = apiFiltersKey(filters);
  const setFilters = (f: ApiFilters) => setSearch((q) => withApiFilters(q, f), { replace: true });
  const pickOf = (d: ApiDim) => (v: string) => setFilters(toggleApiFilter(filters, d, v));
  const pickedOf = (d: ApiDim) => (v: string) => hasApiFilter(filters, d, v);
  const tz = view.utc ? "UTC" : localZone();
  const range = view.range;
  const gran = granularityOf(range);

  const [cur, setCur] = useState<AuditStats | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const seq = useRef(0);

  useEffect(() => {
    localStorage.setItem(VIEW_KEY, JSON.stringify(view));
  }, [view]);

  useEffect(() => {
    const n = ++seq.current;
    setLoading(true);
    api
      .auditStats(orgId, { ...range, tz, filters: encodeApiFilters(filters), compare: view.compare })
      .then((s) => {
        if (n !== seq.current) return;
        setCur(s);
        setError(null);
      })
      .catch((e) => {
        if (n !== seq.current) return;
        setCur(null);
        if (e instanceof ApiError && e.status === 403) {
          setError(e.message.includes("plan")
            ? t("Your plan doesn't include the audit log. Upgrade to see who did what in your organization, and when.")
            : t("Only organization admins can see the audit log."));
        } else {
          setError(e instanceof Error ? e.message : t("Couldn't load statistics."));
        }
      })
      .finally(() => {
        if (n === seq.current) setLoading(false);
      });
  }, [orgId, range.from, range.to, tz, fKey, view.compare]);

  // the breakdown over time: its own request, so switching the dimension doesn't reload the page
  const [seriesDim, setSeriesDim] = useState<ApiDim>("route");
  const [series, setSeries] = useState<AuditStats["series"] | null>(null);
  const sseq = useRef(0);
  useEffect(() => {
    const n = ++sseq.current;
    api
      .auditStats(orgId, { ...range, tz, filters: encodeApiFilters(filters), series: seriesDim, seriesTop: SERIES_TOP })
      .then((s) => n === sseq.current && setSeries(s.series ?? null))
      .catch(() => n === sseq.current && setSeries(null)); // the main request shows the error
  }, [orgId, range.from, range.to, tz, fKey, seriesDim]);

  const setRange = (r: Range, preset = "custom") => setView((v) => ({ ...v, range: r, preset }));
  const today = todayIn(tz);
  const prev = view.compare ? (cur?.previous ?? null) : null;
  const tot = cur?.totals;
  const rate = tot ? failureRate(tot.calls, tot.failures) : 0;
  const prevRate = prev ? failureRate(prev.totals.calls, prev.totals.failures) : undefined;
  const pct = (x: number) => fmtNum(x, { style: "percent", maximumFractionDigits: 1 });

  const timeChart = useMemo(() => {
    const p = points(range, gran, cur?.byDay, cur?.byHourDate);
    const f = points(range, gran, cur?.failuresByDay, cur?.failuresByHourDate);
    const s: Series[] = [
      { id: "calls", label: t("Calls"), slot: 1, values: p.values },
      { id: "failures", label: t("Failures"), slot: 2, values: f.values },
    ];
    return { labels: p.labels, ticks: p.ticks, series: s };
  }, [cur, range, gran]);

  const seriesChart = useMemo(() => {
    const p = points(range, gran);
    if (!series || series.dim !== seriesDim) return { labels: p.labels, ticks: p.ticks, series: [] as Series[] };
    let slot = 0;
    const s: Series[] = series.values.map((v) => ({
      id: v,
      label: apiValueText(seriesDim, v),
      slot: v === "(other)" ? 0 : ++slot,
      values: points(range, gran, series.byDay[v], series.byHourDate?.[v]).values,
    }));
    return { labels: p.labels, ticks: p.ticks, series: s };
  }, [series, seriesDim, range, gran]);

  const rows = (d: ApiDim): RankedRow[] =>
    rankedRows(cur?.dims?.[d], prev ? (prev.dims?.[d] ?? {}) : null).map((r) => ({
      ...r,
      label: <ValueLabel d={d} v={r.key} failures={cur?.dimFailures?.[d]?.[r.key]} />,
      title: r.key,
    }));
  const total = tot?.calls ?? 0;
  const ranked = (d: ApiDim, top = 10) => (
    <RankedCompare rows={rows(d)} total={total} top={top} onPick={pickOf(d)} picked={pickedOf(d)} emptyText={t("Nothing recorded in this period")} />
  );

  const [whoDim, setWhoDim] = useState<"kind" | "token" | "actor" | "client">("kind");
  const [routeDim, setRouteDim] = useState<"route" | "method">("route");
  const [statusDim, setStatusDim] = useState<"statusClass" | "status" | "result">("statusClass");
  const [actionDim, setActionDim] = useState<"action" | "object">("action");

  const card = (title: string, sub: ReactNode, tools: ReactNode, body: ReactNode) => (
    <div className="card pad">
      <div className="chart-head">
        <h2>{title}</h2>
        {sub && <span className="muted">{sub}</span>}
        {tools && <span style={{ marginInlineStart: "auto" }}>{tools}</span>}
      </div>
      {body}
    </div>
  );
  const per = gran === "hour" ? t("per hour") : gran === "day" ? t("per day") : t("per week");
  const logFilters = onOpenLog ? logFiltersFor(range, filters) : null;
  const vsText = prev ? t("vs previous period") : null;

  return (
    <>
      <div className="dash-controls">
        <div className="ctl">
          <span>{t("Period")}</span>
          <Seg
            label={t("Period")}
            value={view.preset}
            options={[...PRESETS.map((p) => [p.id, presetLabel(p.id)] as [string, string]), ["custom", t("Custom")]]}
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
              <span>{t("From")}</span>
              <input type="date" value={range.from} max={range.to} onChange={(e) => e.target.value && setRange({ ...range, from: e.target.value })} />
            </label>
            <label className="ctl">
              <span>{t("To")}</span>
              <input type="date" value={range.to} min={range.from} max={today} onChange={(e) => e.target.value && setRange({ ...range, to: e.target.value })} />
            </label>
          </>
        )}
        <label className="ctl">
          <span>{t("Compare to")}</span>
          <select value={view.compare ? "previous" : "none"} onChange={(e) => setView((v) => ({ ...v, compare: e.target.value === "previous" }))}>
            <option value="none">{t("Nothing")}</option>
            <option value="previous">{t("Previous period")}</option>
          </select>
        </label>
        <div className="ctl">
          <span>{t("Time zone")}</span>
          <Seg
            label={t("Time zone")}
            value={view.utc ? "utc" : "local"}
            options={[["local", t("Local ({zone})", { zone: localZone() })], ["utc", "UTC"]]}
            onChange={(v) => setView((x) => ({ ...x, utc: v === "utc" }))}
          />
        </div>
        {loading && <span className="spinner" aria-label={t("Loading")} />}
      </div>

      <div className="dash-note">
        {t("Counts what the audit log records: changes made through the API (in the app, with API tokens or by support), sign-ins and background jobs. Reads (GET requests) are not recorded, so they are not counted here.")}
      </div>
      {error && <div className="err">{error}</div>}
      <ApiFilterBar filters={filters} onChange={setFilters} />
      {logFilters && encodeApiFilters(filters).length > 0 && (
        <div style={{ marginBottom: 10 }}>
          <button type="button" className="linkbtn" onClick={() => onOpenLog!(logFilters)}>{t("Show these entries in the audit log")}</button>
        </div>
      )}
      {!Object.keys(filters).length && total > 0 && (
        <div className="muted" style={{ fontSize: 12.5, marginBottom: 10 }}>{t("Tip: click a row of a breakdown below to show only its calls.")}</div>
      )}
      {cur?.windowFrom && (
        <div className="dash-note">{t("Your plan shows the audit log from {date} on; earlier calls are not counted.", { date: fmtDateTime(cur.windowFrom) })}</div>
      )}

      <div className="tiles">
        <div className="card tile">
          <div className="t-label">{t("Calls")}</div>
          <div className="t-num tnum">{fmtNum(total)}</div>
          <div className="t-sub">{prev ? <><DeltaChip cur={total} prev={prev.totals.calls} /> {vsText}</> : <span dir="ltr">{range.from} → {range.to}</span>}</div>
        </div>
        <div className="card tile">
          <div className="t-label">{t("Failures")}</div>
          <div className="t-num tnum">{fmtNum(tot?.failures ?? 0)}</div>
          <div className="t-sub">{prev ? <DeltaChip cur={tot?.failures ?? 0} prev={prev.totals.failures} invert /> : null} {t("HTTP 4xx and 5xx, refused sign-ins")}</div>
        </div>
        <div className="card tile">
          <div className="t-label">{t("Failure rate")}</div>
          <div className="t-num tnum">{pct(rate)}</div>
          <div className="t-sub">{prevRate !== undefined ? t("previous: {value}", { value: pct(prevRate) }) : null}</div>
        </div>
        <div className="card tile" title={t("Distinct people (a token counts as its owner) and background components")}>
          <div className="t-label">{t("Distinct actors")}</div>
          <div className="t-num tnum">{fmtNum(tot?.actors ?? 0)}</div>
          <div className="t-sub">{prev ? <DeltaChip cur={tot?.actors ?? 0} prev={prev.totals.actors} /> : null}</div>
        </div>
        <div className="card tile">
          <div className="t-label">{t("API tokens used")}</div>
          <div className="t-num tnum">{fmtNum(tot?.tokens ?? 0)}</div>
          <div className="t-sub">{prev ? <DeltaChip cur={tot?.tokens ?? 0} prev={prev.totals.tokens} /> : null}</div>
        </div>
      </div>

      <div style={{ marginBottom: 16 }}>
        {card(
          t("Calls over time"),
          <>{per} · <span dir="ltr">{tz}</span></>,
          null,
          <SeriesChart labels={timeChart.labels} ticks={timeChart.ticks} series={timeChart.series} kind={gran === "hour" ? "bar" : "line"}
            height={220} unit={t("calls")} emptyText={t("No calls in this period")} />,
        )}
      </div>

      <div style={{ marginBottom: 16 }}>
        {card(t("Weekday and hour"), <>{t("summed over the period")} · <span dir="ltr">{tz}</span></>, null, <WeekHourHeatmap byHourDate={cur?.byHourDate} unit={t("calls")} emptyText={t("No calls in this period")} hint={t("Point at a cell to see its calls")} />)}
      </div>

      <div className="dash-grid">
        {card(
          t("Who"),
          null,
          <Seg label={t("Breakdown")} value={whoDim} onChange={setWhoDim}
            options={[["kind", t("Kind")], ["token", t("API token")], ["actor", t("Person")], ["client", t("Client")]]} />,
          ranked(whoDim),
        )}
        {card(
          t("Routes"),
          t("the API route template"),
          <Seg label={t("Breakdown")} value={routeDim} onChange={setRouteDim} options={[["route", t("Route")], ["method", t("Method")]]} />,
          ranked(routeDim, 12),
        )}
        {card(
          t("Status"),
          t("entries without an HTTP status are not counted here"),
          <Seg label={t("Breakdown")} value={statusDim} onChange={setStatusDim}
            options={[["statusClass", t("Class")], ["status", t("Code")], ["result", t("Result")]]} />,
          ranked(statusDim),
        )}
        {card(
          t("Actions"),
          null,
          <Seg label={t("Breakdown")} value={actionDim} onChange={setActionDim} options={[["action", t("Action")], ["object", t("Object type")]]} />,
          ranked(actionDim, 12),
        )}
        {platform && card(t("Organizations"), null, null, ranked("org", 12))}
      </div>

      <div style={{ marginBottom: 16 }}>
        {card(
          t("Breakdown over time"),
          <>{t("top {n} values", { n: SERIES_TOP })} · {per}</>,
          <select className="dim-select" aria-label={t("Breakdown")} value={seriesDim} onChange={(e) => setSeriesDim(e.target.value as ApiDim)}>
            {API_DIMS.filter((d) => platform || d !== "org").map((d) => <option key={d} value={d}>{apiDimName(d)}</option>)}
          </select>,
          <SeriesChart labels={seriesChart.labels} ticks={seriesChart.ticks} series={seriesChart.series} height={220} unit={t("calls")} emptyText={t("No calls in this period")} />,
        )}
      </div>
    </>
  );
}
