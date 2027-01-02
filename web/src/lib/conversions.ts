import { fmtNum } from "./i18n";
import { formatMoney } from "./money";

/** Revenue per currency as one line ("$49.99 · €10"), largest first; "—" when empty. Never converted. */
export function fmtRevenue(revenue: Record<string, number> | undefined): string {
  const entries = Object.entries(revenue ?? {}).filter(([, v]) => v !== 0);
  if (entries.length === 0) return "—";
  entries.sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  return entries.map(([c, v]) => formatMoney(v, c)).join(" · ");
}

/** a / b as a percentage with at most one decimal ("12.5%"); "—" when b is 0. */
export function pct(a: number, b: number): string {
  if (!b) return "—";
  return fmtNum(a / b, { style: "percent", maximumFractionDigits: 1 });
}
