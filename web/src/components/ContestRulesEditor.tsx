// Superadmin: the referral contest rules inside the bonus formula (docs/REFERRAL_CONTESTS.md) — the switch,
// per period the places, multipliers and minimum, the scopes, the stacking cap, auto-approve, re-award after a
// revocation and excluded countries. Switching on needs the superadmin's confirmation that the rules were
// reviewed for the countries where we operate (the server refuses without it); changing the rules while on
// shows a reminder. The value check of the prizes runs with the formula's (see CurrencyCheck).
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import type { ContestConfig, ContestPeriod, ContestPeriodRules, ContestScope } from "../api/types";
import { CONTEST_ICON, REVOCATION_DAYS, defaultContests, multipliersText, parseCountries, parseMultipliers, rulesChanged, rulesFromConfig, rulesSentences } from "../lib/contestText";
import { fmtDate, t } from "../lib/i18n";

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

/** Whether a save would switch contests on and still lacks the rules-review confirmation. */
export function needsRulesConfirmation(value: ContestConfig | undefined, saved: ContestConfig | undefined): boolean {
  return !!value?.enabled && !saved?.enabled && !value.confirmRulesReviewed;
}

export default function ContestRulesEditor({ value, saved, holdDays, onChange }: {
  value: ContestConfig | undefined;
  /** the contest rules as saved (the switch's state before this edit) */
  saved: ContestConfig | undefined;
  holdDays: number;
  onChange: (c: ContestConfig) => void;
}) {
  const [preview, setPreview] = useState(false);
  const c = value ?? defaultContests();
  const switchingOn = c.enabled && !saved?.enabled;
  const changedWhileOn = c.enabled && !!saved?.enabled && rulesChanged(saved, c);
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
        <button type="button" className="btn btn-ghost btn-sm" aria-expanded={preview} onClick={() => setPreview((v) => !v)}>
          {preview ? t("Hide the rules preview") : t("Preview the rules page")}
        </button>
      </div>
      <div className="muted" style={{ fontSize: 13 }}>
        {t("The organizations with the most confirmed paying friends of a month or a year win a multiplier on their per-payment bonus for the next period. Contest rules are regulated in some countries: switching contests on needs your confirmation that the rules were reviewed for the countries where we operate.")}
      </div>
      {preview && (
        <div className="card pad" style={{ display: "grid", gap: 6, fontSize: 13, background: "var(--surface-2)" }}>
          <strong>{t("The rules page will read (with the settings below, before saving):")}</strong>
          {rulesSentences(rulesFromConfig(c, holdDays)).map((x, i) => <p key={i} style={{ margin: 0 }}>{x}</p>)}
        </div>
      )}
      <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
        <input type="checkbox" checked={c.enabled} onChange={(e) => set((x) => ({ ...x, enabled: e.target.checked, confirmRulesReviewed: false }))} />
        {t("Contests are on (customers see their rank, periods are closed)")}
      </label>
      {switchingOn && (
        <div className="warn-note" role="group" aria-label={t("Rules review")} style={{ display: "grid", gap: 6, margin: 0 }}>
          <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "flex-start" }}>
            <input type="checkbox" checked={!!c.confirmRulesReviewed} onChange={(e) => set((x) => ({ ...x, confirmRulesReviewed: e.target.checked }))} />
            <span>{t("I confirm the contest rules (shown at /referrals/contest-rules) were reviewed for the countries where we operate")}</span>
          </label>
          <span className="muted" style={{ fontSize: 13 }}>
            {t("Required to switch contests on. Your confirmation is saved with the rules and recorded in the audit log.")}{" "}
            {!preview && <button type="button" className="linkbtn" onClick={() => setPreview(true)}>{t("Preview the rules page")}</button>}
          </span>
        </div>
      )}
      {changedWhileOn && (
        <div className="warn-note" style={{ margin: 0 }}>
          {t("Contests are on: saving changes the public rules page. Make sure the changed rules were reviewed for the countries where we operate.")}
        </div>
      )}
      {saved?.enabled && c.enabled && saved.rulesReviewedAt && (
        <div className="muted" style={{ fontSize: 13 }}>{t("Rules review confirmed when contests were switched on, {date}.", { date: fmtDate(saved.rulesReviewedAt) })}</div>
      )}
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
      <div style={{ display: "grid", gap: 2 }}>
        <label className="af-check" style={{ display: "flex", gap: 6, alignItems: "center" }}>
          <input type="checkbox" checked={c.reawardOnRevocation !== false} onChange={(e) => set((x) => ({ ...x, reawardOnRevocation: e.target.checked }))} />
          {t("Re-award a prize lost to a revocation")}
        </label>
        <span className="muted" style={{ fontSize: 13, paddingInlineStart: 24 }}>
          {t("When a winner's friend is removed within {count} days after the close (refund, chargeback, abuse) and the winner no longer wins, the contest is re-ranked and the organization now in that place gets the prize. Off: the winner still loses the prize, but nobody else gets it — the place stays vacant. Applies to contests closed from now on.", { count: REVOCATION_DAYS })}
        </span>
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
