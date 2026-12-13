import { useState } from "react";
import { Gated } from "./Gated";
import { BarChart, RankedBars, ranked } from "./charts";
import { agentLabel, dailyRange, hourOfDayRange, hourlyTimeline, monthlySeries } from "../lib/statsview";
import type { Stats } from "../api/types";

const DAY_MS = 86_400_000;
const todayUTC = () => new Date().toISOString().slice(0, 10);
const daysAgoUTC = (n: number) => new Date(Date.now() - n * DAY_MS).toISOString().slice(0, 10);

// The shared analytics chart body: a month overview, a from/to range that drives the daily and
// hourly views, and the breakdowns. Used by both the single-link and per-campaign detail pages,
// so they render identical charts from one source. `level` gates the richer charts (marketing
// tease) — stats are always collected.
export function StatsView({ stats, level }: { stats: Stats; level: number }) {
  const [from, setFrom] = useState(() => daysAgoUTC(13)); // default: last 14 days (incl. today)
  const [to, setTo] = useState(todayUTC);

  const dayData = dailyRange(stats.byDay, from, to);
  const monthData = monthlySeries(stats.byDay);
  const timeline = hourlyTimeline(stats.byHourDate, from, to);
  const hourProfile = hourOfDayRange(stats.byHourDate, from, to);

  function preset(days: number) {
    setFrom(daysAgoUTC(days - 1));
    setTo(todayUTC());
  }

  return (
    <>
      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Clicks by month</h2><span className="muted">all time (UTC)</span></div>
          <BarChart data={monthData} emptyText="No clicks yet" />
        </div>
      </Gated>

      <div className="card pad range-bar" style={{ marginBottom: 16 }}>
        <label className="range-field">
          <span>From</span>
          <input type="date" value={from} max={to} onChange={(e) => setFrom(e.target.value)} />
        </label>
        <label className="range-field">
          <span>To</span>
          <input type="date" value={to} min={from} max={todayUTC()} onChange={(e) => setTo(e.target.value)} />
        </label>
        <div className="range-presets">
          <button className="iconbtn" onClick={() => preset(7)}>7d</button>
          <button className="iconbtn" onClick={() => preset(30)}>30d</button>
          <button className="iconbtn" onClick={() => preset(90)}>90d</button>
        </div>
      </div>

      <Gated need={2} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Clicks per day</h2><span className="muted">{from} → {to}</span></div>
          <BarChart data={dayData} />
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>Hourly timeline</h2><span className="muted">{from} → {to} · each bar = one hour (UTC)</span></div>
          <div className="chart-scroll">
            <BarChart data={timeline} minWidth={timeline.length * 6} />
          </div>
        </div>
      </Gated>

      <Gated need={3} level={level}>
        <div className="card pad" style={{ marginBottom: 16 }}>
          <div className="chart-head"><h2>By hour of day</h2><span className="muted">summed over {from} → {to} (UTC)</span></div>
          <BarChart data={hourProfile} />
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
