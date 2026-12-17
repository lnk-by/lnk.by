import { useState } from "react";
import { BarChart } from "./charts";

const PRESETS = [7, 30, 90];

// Daily flagged-URL attempts, rendered with the shared BarChart (so it gets the same x-axis date
// ticks and styling as "Clicks per day") plus 7d/30d/90d range presets. Counts every flagged attempt,
// including anonymous "quick shorten" — the one place anonymous abuse is visible. Expects up to ~90
// days of data (oldest-first) and slices to the selected window.
export function TrendChart({ data }: { data: { date: string; count: number }[] }) {
  const [days, setDays] = useState(30);
  const window = data.slice(-days);
  const step = Math.max(1, Math.round(window.length / 8)); // ~8 evenly-spaced ticks, like dailyRange
  const datums = window.map((d, i) => ({
    label: d.date,
    value: d.count,
    tick: i % step === 0 || i === window.length - 1 ? d.date.slice(5) : undefined, // MM-DD
  }));
  const total = window.reduce((s, d) => s + d.count, 0);

  return (
    <div className="card pad">
      <div className="chart-head">
        <h2 style={{ fontSize: 15 }}>Flagged URL attempts</h2>
        <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
          <span className="muted" style={{ fontSize: 12.5 }}>{total} in {window.length}d</span>
          <div className="range-presets">
            {PRESETS.map((p) => (
              <button key={p} className={`iconbtn${days === p ? " key" : ""}`} onClick={() => setDays(p)}>{p}d</button>
            ))}
          </div>
        </div>
      </div>
      <BarChart data={datums} emptyText="No flagged attempts recorded yet." />
    </div>
  );
}
