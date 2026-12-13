import { WorldMap } from "./WorldMap";

// Country breakdown: a choropleth map plus a ranked list with flag, name, share bar, absolute
// count and percentage. Country keys are ISO alpha-2 (or "UNKNOWN"); names come from the
// built-in Intl.DisplayNames (no bundled country table) and flags from the regional-indicator
// codepoints.

const regionNames = typeof Intl !== "undefined" && "DisplayNames" in Intl
  ? new Intl.DisplayNames(["en"], { type: "region" })
  : null;

const isCode = (c: string) => /^[A-Z]{2}$/.test(c);

export function countryName(code: string): string {
  if (!isCode(code)) return code === "UNKNOWN" ? "Unknown" : code;
  try {
    return regionNames?.of(code) ?? code;
  } catch {
    return code;
  }
}

// Emoji flag from the ISO code; a globe for unknown. (Some platforms — notably Windows Chrome —
// don't render flag emoji and will show the two letters instead, which is still legible.)
export function flagEmoji(code: string): string {
  if (!isCode(code)) return "🌐";
  return String.fromCodePoint(...[...code].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
}

export function CountryBreakdown({ byCountry, top = 12 }: { byCountry: Record<string, number>; top?: number }) {
  const rows = Object.entries(byCountry)
    .filter(([, v]) => v > 0)
    .map(([code, value]) => ({ code, value }))
    .sort((a, b) => b.value - a.value);
  const total = rows.reduce((a, r) => a + r.value, 0);
  const max = Math.max(1, ...rows.map((r) => r.value));
  const shown = rows.slice(0, top);

  return (
    <>
      <WorldMap byCountry={byCountry} />
      <div className="card pad" style={{ marginTop: 16 }}>
      <div className="chart-head">
        <h2>Top countries</h2>
        {rows.length > top && <span className="muted">top {top} of {rows.length}</span>}
      </div>
      {rows.length === 0 ? (
        <div className="chart-empty">No data yet</div>
      ) : (
        <div className="ua-rows">
          {shown.map((r) => (
            <div className="ua-row" key={r.code}>
              <span className="ua-icon flag" title={r.code}>{flagEmoji(r.code)}</span>
              <span className="ua-label" title={countryName(r.code)}>{countryName(r.code)}</span>
              <span className="hbar-track"><span className="hbar-fill" style={{ width: `${Math.round((r.value / max) * 100)}%` }} /></span>
              <span className="ua-val tnum">{r.value.toLocaleString()}</span>
              <span className="ua-pct tnum">{Math.round((r.value / total) * 100)}%</span>
            </div>
          ))}
        </div>
      )}
      </div>
    </>
  );
}
