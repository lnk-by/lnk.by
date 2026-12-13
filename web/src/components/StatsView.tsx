import { useState } from "react";
import { Gated } from "./Gated";
import { BarChart, RankedBars, ranked } from "./charts";
import { agentLabel, dailyRange, hourOfDayRange, hourlyTimeline, monthlyYear, yearSpan } from "../lib/statsview";
import type { Stats } from "../api/types";

const DAY_MS = 86_400_000;
const WD = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
const iso = (t: number) => new Date(t).toISOString().slice(0, 10);
const todayUTC = () => iso(Date.now());
const daysAgoUTC = (n: number) => iso(Date.now() - n * DAY_MS);

// Monday (UTC) of the current week.
function mondayUTC(): string {
  const dow = (new Date().getUTCDay() + 6) % 7; // 0 = Monday
  return daysAgoUTC(dow);
}

interface Preset {
  label: string;
  title?: string;
  from: string;
  to: string;
  disabled?: boolean;
}

// A from/to date range with optional one-click presets. The active preset is highlighted.
function RangePicker({
  from,
  to,
  setFrom,
  setTo,
  presets,
}: {
  from: string;
  to: string;
  setFrom: (s: string) => void;
  setTo: (s: string) => void;
  presets?: Preset[];
}) {
  const today = todayUTC();
  return (
    <div className="range-bar">
      <label className="range-field">
        <span>From</span>
        <input type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} />
      </label>
      <label className="range-field">
        <span>To</span>
        <input type="date" value={to} min={from} max={today} onChange={(e) => setTo(e.target.value)} />
      </label>
      {presets && (
        <div className="range-presets">
          {presets.map((p) => (
            <button
              key={p.label}
              className={`iconbtn${p.from === from && p.to === to ? " key" : ""}`}
              title={p.title}
              disabled={p.disabled}
              onClick={() => {
                setFrom(p.from);
                setTo(p.to);
              }}
            >
              {p.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

// The shared analytics chart body: a by-month overview (year stepper), a daily range, the two
// hourly views (chronological timeline + hour-of-day profile), and the breakdowns. Each chart
// carries the time control suited to its granularity. Used by both the single-link and
// per-campaign detail pages. `level` gates the richer charts (a marketing tease — stats are
// always collected).
export function StatsView({ stats, level }: { stats: Stats; level: number }) {
  const today = todayUTC();
  const [dFrom, setDFrom] = useState(() => daysAgoUTC(29)); // daily: last 30 days
  const [dTo, setDTo] = useState(today);
  const [hFrom, setHFrom] = useState(() => daysAgoUTC(29)); // hour-of-day: last 30 days
  const [hTo, setHTo] = useState(today);
  const [tFrom, setTFrom] = useState(today); // timeline: today (single day → no scrollbar)
  const [tTo, setTTo] = useState(today);
  const span = yearSpan(stats.byDay);
  const [year, setYear] = useState(span.max);

  const rangePresets: Preset[] = [
    { label: "7d", from: daysAgoUTC(6), to: today },
    { label: "30d", from: daysAgoUTC(29), to: today },
    { label: "90d", from: daysAgoUTC(89), to: today },
  ];
  // timeline day picker: Today / Yesterday + each day of the current week (future days disabled)
  const weekMon = Date.parse(mondayUTC() + "T00:00:00Z");
  const dayPresets: Preset[] = [
    { label: "Today", title: today, from: today, to: today },
    { label: "Yest.", title: daysAgoUTC(1), from: daysAgoUTC(1), to: daysAgoUTC(1) },
    ...WD.map((w, i) => {
      const d = iso(weekMon + i * DAY_MS);
      return { label: w, title: d, from: d, to: d, disabled: d > today };
    }),
  ];

  const timeline = hourlyTimeline(stats.byHourDate, tFrom, tTo);
  const dense = timeline.length > 48; // > 2 days: switch to a scrollable, legible width

  return (
    <>
      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Clicks by month</h2><span className="muted">{year}</span></div>
          <div className="range-bar">
            <div className="range-presets year-stepper">
              <button className="iconbtn" disabled={year <= span.min} onClick={() => setYear((y) => y - 1)} aria-label="Previous year">‹</button>
              <span className="year-label">{year}</span>
              <button className="iconbtn" disabled={year >= span.max} onClick={() => setYear((y) => y + 1)} aria-label="Next year">›</button>
            </div>
          </div>
          <BarChart data={monthlyYear(stats.byDay, year)} emptyText="No clicks this year" />
        </div>
      </Gated>

      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Clicks per day</h2><span className="muted">{dFrom} → {dTo}</span></div>
          <RangePicker from={dFrom} to={dTo} setFrom={setDFrom} setTo={setDTo} presets={rangePresets} />
          <BarChart data={dailyRange(stats.byDay, dFrom, dTo)} />
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head">
            <h2>Hourly timeline</h2>
            <span className="muted">{tFrom === tTo ? tFrom : `${tFrom} → ${tTo}`} · each bar = one hour (UTC)</span>
          </div>
          <RangePicker from={tFrom} to={tTo} setFrom={setTFrom} setTo={setTTo} presets={dayPresets} />
          <div className="chart-scroll">
            <BarChart data={timeline} minWidth={dense ? timeline.length * 6 : undefined} />
          </div>
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>By hour of day</h2><span className="muted">{hFrom} → {hTo}</span></div>
          <div className="chart-sub">Each bar sums that hour of the day across every day in the selected range.</div>
          <RangePicker from={hFrom} to={hTo} setFrom={setHFrom} setTo={setHTo} presets={rangePresets} />
          <BarChart data={hourOfDayRange(stats.byHourDate, hFrom, hTo)} />
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="breakdown">
          <div className="card pad">
            <div className="chart-head"><h2>Top countries</h2></div>
            <RankedBars data={ranked(stats.byCountry, 8)} />
          </div>
          <div className="card pad">
            <div className="chart-head"><h2>Devices &amp; browsers</h2></div>
            <RankedBars data={ranked(stats.byAgent, 8).map((d) => ({ ...d, label: agentLabel(d.label) }))} />
          </div>
        </div>
      </Gated>
    </>
  );
}
