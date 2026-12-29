// Superadmin: the referral contest rules inside the bonus formula (docs/REFERRAL_CONTESTS.md) — the switch,
// per period the places, multipliers and minimum, the scopes, the stacking cap, auto-approve and excluded
// countries. The value check of the prizes runs with the formula's (see CurrencyCheck).
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import type { ContestConfig, ContestPeriod, ContestPeriodRules, ContestScope } from "../api/types";
import { CONTEST_ICON, defaultContests, multipliersText, parseCountries, parseMultipliers } from "../lib/contestText";
import { t } from "../lib/i18n";

// A text field that commits on blur (so "1." on the way to "1.5" isn't rewritten while typing).
function LazyText({ value, onCommit, width = 160, label, placeholder }: {
  value: string;
  onCommit: (s: string) => void;
  width?: number;
  label: string;
  placeholder?: string;
}) {
  const [text, setText] = useState(value);
  const focused = useRef(false);
  useEffect(() => {
    if (!focused.current) setText(value);
  }, [value]);
  return (
    <input className="fld-input" dir="ltr" style={{ width }} aria-label={label} title={label} placeholder={placeholder} value={text}
      onFocus={() => (focused.current = true)}
      onChange={(e) => setText(e.target.value)}
      onBlur={() => {
        focused.current = false;
        onCommit(text);
      }} />
  );
}

function Num({ value, onChange, label, step = "1" }: { value: number; onChange: (n: number) => void; label: string; step?: string }) {
  return (
    <input className="fld-input" type="number" dir="ltr" min={0} step={step} style={{ width: 90 }} aria-label={label} title={label} value={value}
      onChange={(e) => {
        const n = Number(e.target.value);
        if (Number.isFinite(n)) onChange(n);
      }} />
  );
}

export default function ContestRulesEditor({ value, onChange }: { value: ContestConfig | undefined; onChange: (c: ContestConfig) => void }) {
  const c = value ?? defaultContests();
  const set = (f: (c: ContestConfig) => ContestConfig) => onChange(f(c));
  const setPeriod = (p: ContestPeriod, f: (r: ContestPeriodRules) => ContestPeriodRules) =>
    set((x) => ({ ...x, periods: { ...x.periods, [p]: f(x.periods[p]) } }));
  const toggleScope = (s: ContestScope, on: boolean) =>
    set((x) => ({ ...x, scopes: on ? [...new Set([...x.scopes, s])] : x.scopes.filter((y) => y !== s) }));

  return (
    <div className="card pad" style={{ display: "grid", gap: 10 }}>
      <div className="chart-head" style={{ display: "flex", gap: 10, alignItems: "baseline", flexWrap: "wrap" }}>
        <h2><span aria-hidden="true">{CONTEST_ICON}</span> {t("Contests")}</h2>
        <Link to="/referrals/contest-rules" style={{ fontSize: 13 }}>{t("The public rules page")}</Link>
      </div>
      <div className="muted" style={{ fontSize: 13 }}>
        {t("The organizations with the most confirmed paying friends of a month or a year win a multiplier on their per-payment bonus for the next period. The rules page needs a legal review before contests are switched on.")}
      </div>
      <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
        <input type="checkbox" checked={c.enabled} onChange={(e) => set((x) => ({ ...x, enabled: e.target.checked }))} />
        {t("Contests are on (customers see their rank, periods are closed)")}
      </label>
      <div className="table-wrap">
        <table className="links">
          <thead>
            <tr>
              <th>{t("Period")}</th>
              <th>{t("Places (0 = off)")}</th>
              <th>{t("Multiplier per place")}</th>
              <th>{t("At least paying friends")}</th>
            </tr>
          </thead>
          <tbody>
            {(["month", "year"] as ContestPeriod[]).map((p) => (
              <tr key={p}>
                <td>{p === "year" ? t("Year") : t("Month")}</td>
                <td><Num label={t("Places (0 = off)")} value={c.periods[p].winners} onChange={(n) => setPeriod(p, (r) => ({ ...r, winners: Math.max(0, Math.min(10, Math.round(n))) }))} /></td>
                <td>
                  <LazyText label={t("Multiplier per place")} placeholder="2, 1.5, 1.25" value={multipliersText(c.periods[p].multipliers)}
                    onCommit={(s) => setPeriod(p, (r) => ({ ...r, multipliers: parseMultipliers(s) }))} />
                </td>
                <td><Num label={t("At least paying friends")} value={c.periods[p].minQualified} onChange={(n) => setPeriod(p, (r) => ({ ...r, minQualified: Math.max(1, Math.round(n)) }))} /></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <div style={{ display: "flex", gap: 16, flexWrap: "wrap", alignItems: "center" }}>
        <label className="af-check" style={{ display: "flex", gap: 6, alignItems: "center" }}>
          <input type="checkbox" checked={c.scopes.includes("overall")} onChange={(e) => toggleScope("overall", e.target.checked)} />
          {t("Overall")}
        </label>
        <label className="af-check" style={{ display: "flex", gap: 6, alignItems: "center" }}>
          <input type="checkbox" checked={c.scopes.includes("country")} onChange={(e) => toggleScope("country", e.target.checked)} />
          {t("Per country")}
        </label>
        <label className="af-check" style={{ display: "flex", gap: 6, alignItems: "center" }}>
          <input type="checkbox" checked={c.autoApprove} onChange={(e) => set((x) => ({ ...x, autoApprove: e.target.checked }))} />
          {t("Start prizes without review (flagged winners still wait)")}
        </label>
      </div>
      <label className="field-row" style={{ justifyContent: "flex-start" }}>
        <span style={{ minWidth: 260 }}>{t("Monthly × yearly prizes at most")}</span>
        <Num label={t("Monthly × yearly prizes at most")} step="0.25" value={c.maxMultiplier} onChange={(n) => set((x) => ({ ...x, maxMultiplier: n }))} />
      </label>
      <label className="field-row" style={{ justifyContent: "flex-start" }}>
        <span style={{ minWidth: 260 }}>{t("Countries that don't take part")}</span>
        <LazyText label={t("Countries that don't take part")} placeholder="IT, FR" width={220} value={c.excludedCountries.join(", ")}
          onCommit={(s) => set((x) => ({ ...x, excludedCountries: parseCountries(s) }))} />
      </label>
    </div>
  );
}
