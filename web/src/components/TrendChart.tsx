// A compact bar chart of daily flagged-URL attempts — enough to read the trend at a glance. Counts
// every flagged attempt, including anonymous "quick shorten" (which never shows in the per-account
// numbers), so it's the one place anonymous abuse is visible.
export function TrendChart({ data }: { data: { date: string; count: number }[] }) {
  const max = Math.max(1, ...data.map((d) => d.count));
  const total = data.reduce((s, d) => s + d.count, 0);
  const recent = data.slice(-7).reduce((s, d) => s + d.count, 0);
  return (
    <div className="card pad">
      <div className="chart-head">
        <h2 style={{ fontSize: 15 }}>Flagged URL attempts</h2>
        <span className="muted" style={{ fontSize: 12.5 }}>
          {data.length ? `${total} in ${data.length}d · ${recent} this week` : "no data yet"}
        </span>
      </div>
      {data.length === 0 ? (
        <div className="empty" style={{ padding: "12px 0" }}>No flagged attempts recorded yet.</div>
      ) : (
        <div style={{ display: "flex", alignItems: "flex-end", gap: 2, height: 56, marginTop: 10 }}>
          {data.map((d) => (
            <div key={d.date} title={`${d.date}: ${d.count}`} style={{ flex: 1, display: "flex", alignItems: "flex-end", height: "100%" }}>
              <div style={{ width: "100%", height: `${(d.count / max) * 100}%`, minHeight: 1, background: d.count ? "#c0392b" : "var(--line)", borderRadius: 1 }} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
