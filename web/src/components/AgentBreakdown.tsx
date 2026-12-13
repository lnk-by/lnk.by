import { Glyph, type Family } from "./StatIcons";

// Split the flat byAgent map (device_*, os_*, browser_* …) into three labelled panes, each
// showing an icon, a proportional bar, the absolute count and its share of the pane.

const NICE: Record<string, string> = {
  desktop: "Desktop", tablet: "Tablet", mobile: "Mobile", bot: "Bot", other: "Other",
  windows: "Windows", macos: "macOS", ios: "iOS", linux: "Linux", android: "Android",
  chrome: "Chrome", firefox: "Firefox", edge: "Edge", opera: "Opera", safari: "Safari",
  internet_exporer: "Internet Explorer", ie: "Internet Explorer",
};
const nice = (n: string) => NICE[n] ?? n.replace(/\b\w/g, (c) => c.toUpperCase());

interface Row { name: string; label: string; value: number }

function rowsFor(byAgent: Record<string, number>, prefix: string): Row[] {
  return Object.entries(byAgent)
    .filter(([k, v]) => k.startsWith(prefix) && v > 0)
    .map(([k, value]) => { const name = k.slice(prefix.length); return { name, label: nice(name), value }; })
    .sort((a, b) => b.value - a.value);
}

function Pane({ title, family, prefix, byAgent }: { title: string; family: Family; prefix: string; byAgent: Record<string, number> }) {
  const rows = rowsFor(byAgent, prefix);
  const total = rows.reduce((a, r) => a + r.value, 0);
  const max = Math.max(1, ...rows.map((r) => r.value));
  return (
    <div className="card pad">
      <div className="chart-head"><h2>{title}</h2></div>
      {rows.length === 0 ? (
        <div className="chart-empty">No data yet</div>
      ) : (
        <div className="ua-rows">
          {rows.map((r) => (
            <div className="ua-row" key={r.name}>
              <span className="ua-icon"><Glyph family={family} name={r.name} /></span>
              <span className="ua-label">{r.label}</span>
              <span className="hbar-track"><span className="hbar-fill" style={{ width: `${Math.round((r.value / max) * 100)}%` }} /></span>
              <span className="ua-val tnum">{r.value.toLocaleString()}</span>
              <span className="ua-pct tnum">{Math.round((r.value / total) * 100)}%</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export function AgentBreakdown({ byAgent }: { byAgent: Record<string, number> }) {
  return (
    <div className="breakdown-3">
      <Pane title="Devices" family="device" prefix="device_" byAgent={byAgent} />
      <Pane title="Operating systems" family="os" prefix="os_" byAgent={byAgent} />
      <Pane title="Browsers" family="browser" prefix="browser_" byAgent={byAgent} />
    </div>
  );
}
