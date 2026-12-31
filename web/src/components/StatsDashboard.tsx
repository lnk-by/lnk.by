import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import type { GeoStatus, StatsSummary, SummaryParams } from "../api/types";
import { ExportMenu } from "./ExportMenu";
import { Gated } from "./Gated";
import { LockOverlay, UpgradeOrInvite } from "./Upgrade";
import { WorldMap } from "./WorldMap";
import { countryName, flagEmoji } from "./CountryBreakdown";
import { DeltaChip, RankedCompare, SeriesChart, type RankedRow, type Series } from "./svgcharts";
import {
  PRESETS, compareRange, presetLabel, granularityOf, hourOfDay, localZone, points, presetRange, todayIn,
  type CompareMode, type Range,
} from "../lib/period";
import { fmtDate, fmtNum, t } from "../lib/i18n";
import { perVisitorPeriod } from "../lib/visitors";
import { cityText, geoAttribution, parseCity } from "../lib/cities";
import { filtersFromSearch, filtersKey, hasFilter, toggleFilter, withFilters, type FilterDim, type StatsFilters } from "../lib/statsFilters";
import { DecayCard, FilterBar, LiveChart, TrendCard, WeekHourHeatmap, sourceLabel, special, techLabel, useLive } from "./StatsMore";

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

// Display labels for dimension values (sourceLabel, special, techLabel) live in StatsMore.

function rowsOf(cur?: Record<string, number>, prev?: Record<string, number> | null, label: (k: string) => ReactNode = special): RankedRow[] {
  const keys = new Set([...Object.keys(cur ?? {}), ...Object.keys(prev ?? {})]);
  return [...keys]
    .map((k) => ({ key: k, label: label(k), value: cur?.[k] ?? 0, prev: prev ? (prev[k] ?? 0) : undefined, title: k }))
    .filter((r) => r.value > 0 || (r.prev ?? 0) > 0);
}

// The click breakdowns kept per day and hour: link vs QR, the QR code (?qr=) and the campaign tags. They
// work alike: each value can be a line on the time charts, and the breakdown card ranks them. Only the
// plan feature that unlocks them differs (dimLocked in the dashboard).
// "visitors" is not a breakdown of clicks but the visitor counts (unique, returning), shaped like one by the
// server so they can be lines too; it is offered only as lines (LINE_DIMS), not in the breakdown card.
type ClickDim = "source" | "qr" | "ref" | "utm_source" | "utm_medium" | "utm_campaign" | "visitors";
const CLICK_DIMS: ClickDim[] = ["source", "qr", "ref", "utm_source", "utm_medium", "utm_campaign"];
const LINE_DIMS: ClickDim[] = [...CLICK_DIMS, "visitors"];
const dimName = (d: ClickDim) => (d === "source" ? t("Link or QR") : d === "qr" ? t("QR code") : d === "visitors" ? t("Visitors") : d);
// "2026-12-27", or "2026-12-01 → 2026-12-27"
const spanText = (r: { from: string; to: string }) => (r.from === r.to ? r.from : `${r.from} → ${r.to}`);
const visitorLabel = (v: string) => (v === "returning" ? t("Returning visitors") : t("Unique visitors"));
// the link parameter a breakdown comes from
const dimParam = (d: ClickDim) => (d === "ref" ? "?ref= / ?via=" : `?${d}=`);
const splitLine = (id: string): [ClickDim, string] => {
  const i = id.indexOf(":");
  return [id.slice(0, i) as ClickDim, id.slice(i + 1)];
};
// values of one breakdown offered as lines at a time (the most clicked in the period)
const MAX_PICK_VALUES = 10;
// stand-in rows of a locked breakdown (blurred)
const SAMPLE_ROWS: RankedRow[] = [
  { key: "a", label: "newsletter", value: 42 },
  { key: "b", label: "facebook", value: 27 },
  { key: "c", label: "poster", value: 12 },
];

// stand-in rows of the locked Cities card (blurred)
const SAMPLE_CITIES: RankedRow[] = [
  { key: "a", label: "Berlin", value: 38 },
  { key: "b", label: "Tel Aviv", value: 24 },
  { key: "c", label: "Lyon", value: 11 },
];
// stand-in countries of the locked map (blurred, below stats level 3)
const SAMPLE_COUNTRIES: Record<string, number> = { US: 40, DE: 25, IN: 14, IL: 18, FR: 10, BR: 8, GB: 12, JP: 6 };
const cityLabel = (v: string) => <>{flagEmoji(parseCity(v).country)} {cityText(v)}</>;

// The time charts show all clicks and, picked by the viewer, values of the breakdowns above. A line keeps
// its colour slot while it is shown; at most one line per slot.
const SLOTS = [1, 2, 3, 4, 5];
type Lines = Record<string, number>; // line id ("all" or "<dim>:<value>") -> colour slot
const ALL_ONLY: Lines = { all: 1 };

const sum = (m?: Record<string, number>) => Object.values(m ?? {}).reduce((a, b) => a + b, 0);

/** A segmented toggle. */
export function Seg<T extends string>({ value, options, onChange, label }: { value: T; options: [T, string][]; onChange: (v: T) => void; label: string }) {
  return (
    <div className="seg" role="group" aria-label={label}>
      {options.map(([v, l]) => (
        <button key={v} type="button" aria-pressed={v === value} onClick={() => onChange(v)}>{l}</button>
      ))}
    </div>
  );
}

/** The breakdown picker (of CLICK_DIMS): a compact list, as six names do not fit a segmented toggle. */
function DimSelect({ value, onChange, label, dims = CLICK_DIMS }: { value: ClickDim; onChange: (d: ClickDim) => void; label: string; dims?: ClickDim[] }) {
  return (
    <select className="dim-select" aria-label={label} value={value} onChange={(e) => onChange(e.target.value as ClickDim)}>
      {dims.map((d) => <option key={d} value={d}>{dimName(d)}</option>)}
    </select>
  );
}

function Card({ title, sub, children, tools }: { title: string; sub?: ReactNode; children: ReactNode; tools?: ReactNode }) {
  return (
    <div className="card pad">
      <div className="chart-head">
        <h2>{title}</h2>
        {sub && <span className="muted">{sub}</span>}
        {tools && <span style={{ marginInlineStart: "auto" }}>{tools}</span>}
      </div>
      {children}
    </div>
  );
}

export function StatsDashboard({
  scope,
  level,
  cityStats = false,
  items,
  onSummary,
  extraTiles,
}: {
  scope: Scope;
  level: number;
  /** the plan shows the Cities breakdown (cityStats); without it the card is an upsell */
  cityStats?: boolean;
  items?: CompareItem[];
  /** called with each loaded summary of the main scope (e.g. per-link clicks for a table) */
  onSummary?: (s: StatsSummary | null) => void;
  extraTiles?: ReactNode;
}) {
  const [view, setView] = useState<View>(loadView);
  // drill-down filters, kept in the page URL (?f=dim:value) so a filtered view can be shared and reloaded;
  // they narrow every request of the page, comparisons included (statsLevel 3)
  const [search, setSearch] = useSearchParams();
  const urlFilters = useMemo(() => filtersFromSearch(search), [search]);
  const canFilter = level >= 3;
  const filters: StatsFilters = canFilter ? urlFilters : {};
  const fKey = filtersKey(filters);
  const setFilters = (f: StatsFilters) => setSearch((q) => withFilters(q, f), { replace: true });
  const pickOf = (d: FilterDim) => (canFilter ? (v: string) => setFilters(toggleFilter(filters, d, v)) : undefined);
  const pickedOf = (d: FilterDim) => (v: string) => hasFilter(filters, d, v);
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
    const base = { ...scope, tz, top: scope.top ?? 1000, filters };
    const reqs: Promise<unknown>[] = [
      api.statsSummary({ ...base, ...range }),
      cmpRange && !multi ? api.statsSummary({ ...base, ...cmpRange, top: 1 }) : Promise.resolve(null),
      multi ? Promise.all(items!.map((it) => api.statsSummary({ ...it.scope, filters, tz, ...range, top: 1 }))) : Promise.resolve([]),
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
        setError(e instanceof Error ? e.message : t("Couldn't load statistics."));
        onSummaryRef.current?.(null);
      })
      .finally(() => {
        if (n === seq.current) setLoading(false);
      });
    // keyed by value (scopeKey, itemsKey, cmpKey), not by object identity
  }, [scopeKey, itemsKey, range.from, range.to, cmpKey, tz, multi, fKey]);

  // the GeoIP database: whether this server collects cities, and whose data it is (the attribution)
  const [geo, setGeo] = useState<GeoStatus | null>(null);
  useEffect(() => {
    let alive = true;
    api.statsGeo().then((g) => alive && setGeo(g)).catch(() => {});
    return () => { alive = false; };
  }, []);

  const gran = granularityOf(range);
  const { live, paused: livePaused } = useLive(scope, filters, level >= 3);
  const card = (title: string, sub: ReactNode, tools: ReactNode, body: ReactNode) => (
    <div className="card pad" style={{ marginBottom: 16 }}>
      <div className="chart-head">
        <h2>{title}</h2>
        {sub && <span className="muted">{sub}</span>}
        {tools && <span style={{ marginInlineStart: "auto" }}>{tools}</span>}
      </div>
      {body}
    </div>
  );

  // lines of the clicks-over-time chart (see Lines); QR code names come from the link's codes
  const oneKey = scope.keys?.length === 1 ? scope.keys[0] : null;
  const [lines, setLines] = useState<Lines>(ALL_ONLY);
  const [codeNames, setCodeNames] = useState<Record<string, string>>({});
  useEffect(() => {
    setLines(ALL_ONLY);
    setCodeNames({});
    if (!oneKey) return;
    let alive = true;
    api
      .listQRCodes(oneKey)
      .then((list) => alive && setCodeNames(Object.fromEntries(list.map((c) => [c.ref, c.name || c.ref]))))
      .catch(() => {}); // e.g. another org's link on the platform view: refs are shown instead
    return () => { alive = false; };
  }, [scopeKey, oneKey, level]);
  // QR statistics come with stats level 3 or the plan's qrStats switch; the server decides, so below level
  // 3 they are on when the summary carries the (QR-only) breakdowns. Tags need level 3. A locked
  // breakdown is still offered: its lines blur the chart and its list is blurred, with an upgrade nudge.
  const qrOk = level >= 3 || !!cur?.dims;
  const showPicks = !multi;
  const dimLocked = (d: ClickDim) => (d === "source" || d === "qr" ? !qrOk : level < 3);
  const lineLocked = (id: string) => id !== "all" && dimLocked(splitLine(id)[0]);
  const valueLabel = (d: ClickDim, v: string) =>
    d === "source" ? sourceLabel(v) : d === "qr" ? (codeNames[v] ?? special(v)) : d === "visitors" ? visitorLabel(v) : special(v);
  // a line's name: link/QR and QR codes read on their own, a tag goes with its parameter
  const lineLabel = (id: string) => {
    if (id === "all") return t("All clicks");
    const [d, v] = splitLine(id);
    if (v === "*") return t("Each {param} value", { param: dimName(d) });
    return d === "source" || d === "qr" || d === "visitors" ? valueLabel(d, v) : `${d}=${special(v)}`;
  };
  const [pickDim, setPickDim] = useState<ClickDim>("source");
  // the picked breakdown's values offered as lines: the most clicked in the period, plus the link's QR
  // codes even without scans; a locked breakdown with no known values gets one locked stand-in
  const pickValues = useMemo(() => {
    if (pickDim === "source") return ["link", "qr"];
    if (pickDim === "visitors") return ["unique", "returning"];
    const counts = cur?.dims?.[pickDim] ?? {};
    const vals = Object.keys(counts).sort((a, b) => counts[b] - counts[a]).slice(0, MAX_PICK_VALUES);
    if (pickDim === "qr") for (const r of Object.keys(codeNames)) if (!vals.includes(r)) vals.push(r);
    if (vals.length === 0 && dimLocked(pickDim)) vals.push("*");
    return vals;
  }, [pickDim, cur, codeNames, qrOk, level]);
  // the chips: all clicks, the shown lines of other breakdowns (so they can be turned off), the picked one's values
  const pickIds = [
    "all",
    ...Object.keys(lines).filter((id) => id !== "all" && splitLine(id)[0] !== pickDim),
    ...pickValues.map((v) => `${pickDim}:${v}`),
  ];
  const toggleLine = (id: string) =>
    setLines((ls) => {
      if (id in ls) {
        if (Object.keys(ls).length === 1) return ls; // keep at least one line
        const rest = { ...ls };
        delete rest[id];
        return rest;
      }
      const used = new Set(Object.values(ls));
      const slot = SLOTS.find((x) => !used.has(x));
      return slot ? { ...ls, [id]: slot } : ls;
    });
  const linesFull = Object.keys(lines).length >= SLOTS.length;
  const lineData = <T,>(m: Record<string, Record<string, T>> | undefined, id: string): T | undefined => {
    const [d, v] = splitLine(id);
    return m?.[d]?.[v];
  };
  // the lines drawn: the picked ones a plan allows, in slot order (a locked pick blurs the chart instead)
  const drawn = useMemo((): [string, number][] => {
    if (multi) return [];
    const ok = Object.entries(lines).filter(([id]) => !lineLocked(id));
    return (ok.length ? ok : Object.entries(ALL_ONLY)).sort((a, b) => a[1] - b[1]);
  }, [lines, multi, qrOk, level]);

  const timeChart = useMemo(() => {
    if (!cur) return null;
    const p = points(range, gran, cur.byDay, cur.byHourDate);
    const series: Series[] = [];
    if (multi) {
      itemSums.forEach((s, i) => {
        series.push({ id: items![i].id, label: items![i].label, slot: i + 1, values: points(range, gran, s.byDay, s.byHourDate).values });
      });
    } else {
      for (const [id, slot] of drawn) {
        if (id === "all") {
          const label = drawn.length > 1 ? t("All clicks") : cmpRange ? t("This period") : t("Clicks");
          series.push({ id: "cur", label, slot, values: p.values });
        } else {
          const values = points(range, gran, lineData(cur.dimsByDay, id), lineData(cur.dimsByHourDate, id)).values;
          // weeks add up days: a visitor who came on two days of the week counts twice, so say so
          const label = gran === "week" && splitLine(id)[0] === "visitors" ? t("{line} (daily, summed per week)", { line: lineLabel(id) }) : lineLabel(id);
          series.push({ id, label, slot, values });
        }
      }
      const all = drawn.find(([id]) => id === "all");
      if (cmpRange && prev && all) {
        const q = points(cmpRange, gran, prev.byDay, prev.byHourDate);
        series.push({ id: "prev", label: view.compare === "year" ? t("A year earlier") : t("Compared period"), slot: all[1], values: q.values, pointLabels: q.labels, compare: true });
      }
    }
    return { labels: p.labels, ticks: p.ticks, series };
  }, [cur, prev, itemSums, range, gran, multi, items, cmpRange, view.compare, drawn, codeNames]);

  const hourChart = useMemo(() => {
    if (!cur) return null;
    const labels = Array.from({ length: 24 }, (_, h) => `${String(h).padStart(2, "0")}:00`);
    const ticks = labels.map((l, h) => (h % 3 === 0 ? l.slice(0, 2) : undefined));
    let series: Series[];
    if (multi) {
      series = itemSums.map((s, i) => ({ id: items![i].id, label: items![i].label, slot: i + 1, values: hourOfDay(s.byHour) }));
    } else {
      // the same lines as clicks over time
      series = drawn.map(([id, slot]) =>
        id === "all"
          ? { id: "cur", label: drawn.length > 1 ? t("All clicks") : cmpRange ? t("This period") : t("Clicks"), slot, values: hourOfDay(cur.byHour) }
          : { id, label: lineLabel(id), slot, values: hourOfDay(lineData(cur.dimsByHour, id)) },
      );
      const all = drawn.find(([id]) => id === "all");
      if (cmpRange && prev && all) {
        series.push({ id: "prev", label: t("Compared period"), slot: all[1], values: hourOfDay(prev.byHour), compare: true });
      }
    }
    return { labels, ticks, series };
  }, [cur, prev, itemSums, multi, items, cmpRange, drawn, codeNames]);

  const [cardDim, setCardDim] = useState<ClickDim>("source");
  const [techDim, setTechDim] = useState<"device" | "os" | "browser">("device");

  const setRange = (r: Range, preset = "custom") => setView((v) => ({ ...v, range: r, preset }));
  const today = todayIn(tz);
  const dims = cur?.dims;
  const pdims = cmpRange && !multi ? (prev?.dims ?? {}) : null;
  const qrScans = dims?.source?.qr ?? 0;
  // the countries the map highlights: those the page is filtered by, and those of the picked cities
  const highlighted = useMemo(() => {
    const set = new Set(filters.country ?? []);
    for (const v of filters.city ?? []) {
      const c = parseCity(v).country;
      if (c) set.add(c);
    }
    return (c: string) => set.has(c);
    // by value (fKey)
  }, [fKey]);
  // the map: below stats level 3 a blurred sample (as the cards around it); otherwise always shown, with a
  // note when no click of the period has a known country (all UNKNOWN: no GeoIP database and no edge header)
  const mapCard = level < 3 ? (
    <WorldMap byCountry={SAMPLE_COUNTRIES} />
  ) : (
    <WorldMap
      byCountry={dims?.country ?? {}}
      onPick={pickOf("country")}
      picked={highlighted}
      emptyText={sum(dims?.country) > 0
        ? t("None of these clicks has a known country: this server has no GeoIP database and gets no country from its CDN.")
        : t("No clicks in this period")}
    />
  );
  const cmpTitle = cmpRange ? `${cmpRange.from} → ${cmpRange.to}` : undefined;
  // nothing in the selected period but something in the compared one: only the faded comparison is visible
  const emptyNote = cmpRange && prev && cur && !multi && cur.total === 0 && prev.total > 0 ? (
    <div className="muted" style={{ fontSize: 12.5, marginTop: 6 }}>
      {t("No clicks in this period. The faded marks show the compared period, {period}.", { period: spanText(cmpRange) })}
    </div>
  ) : null;
  // visitor codes live one counting period: say which, and that a range across periods counts a person per period
  const periods = [...new Set((cur?.visitorPeriods ?? []).map((p) => p.period))];
  const dailyOnly = periods.length > 0 && periods.every((p) => p === "day");
  const visitorsPer = periods.length === 1
    ? t("counted {per}", { per: perVisitorPeriod(periods[0]) })
    : periods.length > 1 ? t("counting period changed in this range") : "";
  const visitorsHelp = t("Distinct anonymous visitors (bots excluded). Each visitor code lives one counting period, so a person who comes back in another period counts again.");
  const returningHelp = t("Visitors who had already clicked on an earlier day, within their counting period.");

  // one card for all the breakdowns of CLICK_DIMS, as a share of all clicks
  const breakdownCard = (
    <Card
      title={t("Sources and tags")}
      sub={cardDim === "source" ? t("link clicks vs QR scans") : t("{param} on the link", { param: dimParam(cardDim) })}
      tools={<DimSelect label={t("Breakdown")} value={cardDim} onChange={setCardDim} />}
    >
      {dimLocked(cardDim) ? (
        <div className="locked-wrap">
          <div className="locked-content" aria-hidden="true"><RankedCompare rows={SAMPLE_ROWS} /></div>
          <LockOverlay note={t("Available on a higher plan")} field={cardDim === "source" || cardDim === "qr" ? "qrStats" : undefined} />
        </div>
      ) : (
        <RankedCompare
          rows={rowsOf(dims?.[cardDim], pdims?.[cardDim], (v) => valueLabel(cardDim, v))}
          total={sum(dims?.source)}
          emptyText={t("Nothing recorded in this period")}
          onPick={cardDim === "visitors" ? undefined : pickOf(cardDim)}
          picked={cardDim === "visitors" ? undefined : pickedOf(cardDim)}
        />
      )}
    </Card>
  );

  // the Cities card: approximate by nature (a mobile network or VPN shows its provider's city); an upsell
  // without the plan's cityStats; a note when this server collects no cities at all
  const noCities = geo?.resolver && !geo.city
    ? geo.cityDisabled
      ? t("City lookup is turned off on this server.")
      : t("This server's GeoIP database has no cities. An administrator can install a City database.")
    : null;
  // the countries the page (and so this card) is narrowed to: "Cities · 🇮🇱 Israel ×", × clears that country
  const cityCountries = cityStats ? (filters.country ?? []) : [];
  const cityCard = (
    <Card
      title={t("Cities")}
      tools={cityCountries.length > 0 && (
        <span className="city-countries" role="group" aria-label={t("Showing the cities of")}>
          {cityCountries.map((c) => (
            <span key={c} className="filter-chip">
              <bdi>{flagEmoji(c)} {countryName(c)}</bdi>
              <button type="button" onClick={() => pickOf("country")?.(c)}
                aria-label={t("Show the cities of every country, not only {country}", { country: countryName(c) })}>×</button>
            </span>
          ))}
        </span>
      )}
      sub={
        <span title={t("Cities are approximate: mobile networks and VPNs often show the provider's city, not the visitor's.")} tabIndex={0}>
          {t("approximate")} ⓘ
        </span>
      }
    >
      {cityStats ? (
        <>
          {noCities && !sum(dims?.city) && <div className="muted" style={{ fontSize: 12.5, marginBottom: 6 }}>{noCities}</div>}
          <RankedCompare
            rows={rowsOf(dims?.city, pdims?.city, cityLabel)}
            total={sum(dims?.country)}
            top={12}
            emptyText={t("No cities recorded in this period")}
            onPick={pickOf("city")}
            picked={pickedOf("city")}
          />
        </>
      ) : (
        <div className="locked-wrap">
          <div className="locked-content" aria-hidden="true"><RankedCompare rows={SAMPLE_CITIES} /></div>
          <LockOverlay note={t("See which cities your clicks come from on a higher plan")} field="cityStats" />
        </div>
      )}
    </Card>
  );
  const attribution = geoAttribution(geo && (geo.loaded || !geo.resolver) ? geo.vendor : undefined);

  const teaser = !multi && Object.keys(lines).some(lineLocked);

  // checkboxes that pick the lines of the time charts (shared by both); they are the charts' legend too
  const linePicks = (bars: boolean) => (
    <div className="line-picks" role="group" aria-label={t("Lines on the chart")}>
      <label className="line-dim">
        <span className="muted">{t("Lines by")}</span>
        <DimSelect label={t("Lines by")} value={pickDim} onChange={setPickDim} dims={LINE_DIMS} />
      </label>
      {pickIds.map((id) => {
        const on = id in lines;
        const off = !on && linesFull;
        const [d, v] = id === "all" ? ["source" as ClickDim, ""] : splitLine(id);
        return (
          <label
            key={id}
            className={"line-pick" + (on ? " on" : "") + (off ? " off" : "")}
            title={off ? t("Up to 5 lines at a time") : id !== "all" && d !== "source" && v !== "*" ? `?${d}=${v}` : undefined}
          >
            <input type="checkbox" checked={on} disabled={off || (on && Object.keys(lines).length === 1)} onChange={() => toggleLine(id)} />
            <span className="line-swatch" style={on ? { background: `var(--series-${lines[id]})` } : undefined} aria-hidden="true" />
            {lineLabel(id)}
            {lineLocked(id) && <span className="line-lock" aria-label={t("Available on a higher plan")}>🔒</span>}
          </label>
        );
      })}
      {cmpRange && prev && "all" in lines && (
        <>
          <span className="chart-legend-item line-cmp">
            <svg width="18" height="10" aria-hidden="true">
              {bars ? (
                <rect x="2" y="1" width="14" height="8" rx="2" fill={`var(--series-${lines.all})`} />
              ) : (
                <line x1="1" y1="5" x2="17" y2="5" stroke={`var(--series-${lines.all})`} strokeWidth="2" />
              )}
            </svg>
            {t("This period")} <span dir="ltr">{spanText(range)}</span>
          </span>
          <span className="chart-legend-item line-cmp">
            <svg width="18" height="10" aria-hidden="true">
              {bars ? (
                <rect x="2" y="1" width="14" height="8" rx="2" fill={`var(--series-${lines.all})`} opacity={0.35} />
              ) : (
                <line x1="1" y1="5" x2="17" y2="5" stroke={`var(--series-${lines.all})`} strokeWidth="2" strokeDasharray="4 3" opacity={0.6} />
              )}
            </svg>
            {view.compare === "year" && !bars ? t("A year earlier") : t("Compared period")} <span dir="ltr">{spanText(cmpRange)}</span>
          </span>
        </>
      )}
    </div>
  );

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
        {!multi && (
          <label className="ctl">
            <span>{t("Compare to")}</span>
            <select value={view.compare} onChange={(e) => setView((v) => ({ ...v, compare: e.target.value as CompareMode }))}>
              <option value="none">{t("Nothing")}</option>
              <option value="previous">{t("Previous period")}</option>
              <option value="year">{t("Same period last year")}</option>
              <option value="custom">{t("Custom period…")}</option>
            </select>
          </label>
        )}
        {!multi && view.compare === "custom" && (
          <label className="ctl">
            <span>{t("Starting")}</span>
            <input type="date" value={view.compareFrom ?? ""} max={today} onChange={(e) => setView((v) => ({ ...v, compareFrom: e.target.value || undefined }))} />
          </label>
        )}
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
        <ExportMenu params={{ ...scope, tz, ...range, filters }} level={level} />
      </div>

      {error && <div className="err">{error}</div>}
      <FilterBar filters={filters} onChange={setFilters} codeNames={codeNames} />
      {canFilter && !Object.keys(filters).length && cur && cur.total > 0 && (
        <div className="muted" style={{ fontSize: 12.5, marginBottom: 10 }}>{t("Tip: click a referrer, country, device or tag below to show only its clicks.")}</div>
      )}
      {cur?.historyFrom && (
        <div className="dash-note">{t("Your plan keeps statistics from {date} on; earlier days are not shown.", { date: fmtDate(cur.historyFrom.slice(0, 10) + "T00:00:00Z", { dateStyle: "medium", timeZone: "UTC" }) })}</div>
      )}
      {multi && <div className="dash-note">{t("Comparing {count} items side by side. Tiles and breakdowns cover all of them together.", { count: items!.length })}</div>}

      <div className="tiles">
        <div className="card tile">
          <div className="t-label">{t("Clicks")}</div>
          <div className="t-num tnum">{fmtNum(cur?.total ?? 0)}</div>
          <div className="t-sub">{cmpRange && prev ? <><DeltaChip cur={cur?.total ?? 0} prev={prev.total} title={`${cmpTitle}: ${fmtNum(prev.total)}`} /> {view.compare === "year" ? t("vs last year") : t("vs compared period")}</> : <span dir="ltr">{range.from} → {range.to}</span>}</div>
        </div>
        {qrOk ? (
          <div className="card tile">
            <div className="t-label">{t("QR scans")}</div>
            <div className="t-num tnum">{fmtNum(qrScans)}</div>
            <div className="t-sub">{pdims ? <DeltaChip cur={qrScans} prev={pdims.source?.qr ?? 0} /> : null}</div>
          </div>
        ) : (
          // a tease: the count is not sent below level 3, so the blurred number is a placeholder
          <div className="card tile">
            <div className="t-label">{t("QR scans")}</div>
            <div className="t-num tnum locked-content" aria-hidden="true">128</div>
            <div className="t-sub"><UpgradeOrInvite field="qrStats" label={t("Upgrade to unlock")} hint={false} /></div>
          </div>
        )}
        {scope.keys?.length !== 1 && <div className="card tile">
          <div className="t-label">{t("Links clicked")}</div>
          <div className="t-num tnum">{fmtNum(cur?.linkCount ?? 0)}</div>
          <div className="t-sub">{cmpRange && prev ? <DeltaChip cur={cur?.linkCount ?? 0} prev={prev.linkCount} /> : null}</div>
        </div>}
        <div className="card tile" title={visitorsHelp}>
          <div className="t-label">{t("Unique visitors")}</div>
          <div className="t-num tnum">{fmtNum(cur?.visitors ?? 0)}</div>
          <div className="t-sub">{cmpRange && prev ? <><DeltaChip cur={cur?.visitors ?? 0} prev={prev.visitors} /> </> : null}{visitorsPer}</div>
        </div>
        <div className="card tile" title={returningHelp}>
          <div className="t-label">{t("Returning visitors")}</div>
          <div className="t-num tnum">{dailyOnly ? "—" : fmtNum(cur?.returning ?? 0)}</div>
          <div className="t-sub">
            {dailyOnly
              ? t("not counted when visitors are counted per day")
              : <>{cmpRange && prev ? <><DeltaChip cur={cur?.returning ?? 0} prev={prev.returning} /> </> : null}{t("came back on another day")}</>}
          </div>
        </div>
        <div className="card tile">
          <div className="t-label">{t("Bots filtered out")}</div>
          <div className="t-num tnum">{fmtNum(cur?.bots ?? 0)}</div>
          <div className="t-sub">{t("crawlers and scanners, not counted above")}</div>
        </div>
        {level >= 3 && (
          <div className="card tile" title={t("Refreshed every 20 seconds while this page is open")}>
            <div className="t-label"><span className={"live-dot" + (livePaused ? " paused" : "")} aria-hidden="true" />{t("Last hour")}</div>
            <div className="t-num tnum">{live ? fmtNum(live.total) : "—"}</div>
            <div className="t-sub">{livePaused ? t("paused while the page is hidden") : t("clicks in the last 60 minutes")}</div>
          </div>
        )}
        {extraTiles}
      </div>

      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head">
            <h2>{t("Clicks over time")}</h2>
            <span className="muted">
              {gran === "hour" ? t("per hour") : gran === "day" ? t("per day") : t("per week")} · <span dir="ltr">{tz}</span>
              {cmpTitle && !multi ? <> · {t("compared with {period}", { period: cmpTitle })}</> : ""}
            </span>
          </div>
          {timeChart && teaser && <div className="chart-tools">{linePicks(gran === "hour")}</div>}
          {timeChart && (
            <div className={teaser ? "locked-wrap" : undefined}>
              <div className={teaser ? "locked-content" : undefined} aria-hidden={teaser || undefined}>
                <SeriesChart
                  labels={timeChart.labels}
                  ticks={timeChart.ticks}
                  series={timeChart.series}
                  kind={gran === "hour" && !multi ? "bar" : "line"}
                  height={220}
                  legend={teaser ? <span /> : showPicks ? linePicks(gran === "hour") : undefined}
                />
              </div>
              {teaser && <LockOverlay note={t("These lines are available on a higher plan")} />}
            </div>
          )}
          {emptyNote}
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>{t("By hour of day")}</h2><span className="muted">{t("summed over the period")} · <span dir="ltr">{tz}</span></span></div>
          {hourChart && (
            <SeriesChart
              labels={hourChart.labels}
              ticks={hourChart.ticks}
              series={hourChart.series}
              kind="bar"
              legend={showPicks ? linePicks(true) : undefined}
            />
          )}
          {emptyNote}
        </div>
      </Gated>

      <Gated need={3} level={level}>
        {card(t("Weekday and hour"), <>{t("summed over the period")} · <span dir="ltr">{tz}</span></>, null, <WeekHourHeatmap byHourDate={cur?.byHourDate} />)}
      </Gated>

      {level < 3 && !multi && <div className="dash-grid">{breakdownCard}{cityStats && cityCard}</div>}
      <Gated need={3} level={level}>
        <>
          <div className="dash-grid">
            <Card title={t("Referrers")} sub={t("where clicks came from")}>
              <RankedCompare rows={rowsOf(dims?.referrer, pdims?.referrer)} total={sum(dims?.referrer)} onPick={pickOf("referrer")} picked={pickedOf("referrer")} />
            </Card>
            {level >= 3 && breakdownCard}
            <div className="dash-wide">{mapCard}</div>
            <Card title={t("Countries")} sub={cityStats && canFilter ? t("click one to see its cities") : undefined}>
              <RankedCompare
                rows={rowsOf(dims?.country, pdims?.country, (c) => <>{flagEmoji(c)} {countryName(c)}</>)}
                total={sum(dims?.country)}
                top={12}
                onPick={pickOf("country")}
                picked={pickedOf("country")}
              />
            </Card>
            {cityCard}
            <Card
              title={t("Technology")}
              tools={<Seg label={t("Breakdown")} value={techDim} onChange={setTechDim} options={[["device", t("Device")], ["os", t("OS")], ["browser", t("Browser")]]} />}
            >
              <RankedCompare rows={rowsOf(dims?.[techDim], pdims?.[techDim], techLabel)} total={sum(dims?.[techDim])} onPick={pickOf(techDim)} picked={pickedOf(techDim)} />
            </Card>
          </div>
        </>
      </Gated>

      {!multi && (
        <Gated need={3} level={level}>
          <TrendCard scope={scope} filters={filters} range={range} tz={tz} gran={gran} enabled={level >= 3} cityStats={cityStats} codeNames={codeNames} card={card} />
        </Gated>
      )}

      {!multi && (
        <Gated need={2} level={level}>
          <DecayCard scope={scope} filters={filters} range={range} tz={tz} enabled={level >= 2} single={scope.keys?.length === 1} card={card} />
        </Gated>
      )}

      <Gated need={3} level={level}>
        {card(t("Live"), <>{t("clicks per minute, last 60 minutes")} · <span dir="ltr">{tz}</span></>, null, <LiveChart live={live} tz={tz} />)}
      </Gated>

      {/* the GeoIP database's licence asks for this notice wherever its data is shown (kept in English: licence wording) */}
      {attribution && (
        <div className="muted" style={{ fontSize: 12, marginTop: 8 }} dir="ltr">
          <a href={attribution.href} target="_blank" rel="noopener noreferrer">{attribution.text}</a>
        </div>
      )}
    </>
  );
}
