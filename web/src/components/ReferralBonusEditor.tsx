// Superadmin: the Referral bonus formula (docs/REFERRALS.md, "Referral bonus configuration") — rates per
// currency and feature, the per-referral cap, slots, hold, milestones, per-friends steps, the step bonus,
// the ceiling and the program settings —
// with the server's live value check (POST /admin/referral-bonus/check) as you type.
import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "../api/client";
import type { ReferralConfig, ReferralCurrencyValue, ReferralEvaluation, ReferralSettings } from "../api/types";
import { deltaList, featureName, MILESTONE_FEATURES, RATE_FEATURES } from "../lib/bonus";
import { fmtNum, t } from "../lib/i18n";
import { currencyDigits, formatMoney } from "../lib/money";
import { oneUnit, resyncConfirm, resyncResultText } from "../lib/referralText";
import { useConfirm } from "./Confirm";
import ContestRulesEditor, { needsRulesConfirmation } from "./ContestRulesEditor";
import { fmtMultiplier } from "../lib/contestText";

// A number field that lets you type freely ("0.", "") and reports a number, or null when empty.
function NumInput({ value, onChange, step = "1", min = 0, width = 90, label }: {
  value: number | null;
  onChange: (v: number | null) => void;
  step?: string;
  min?: number;
  width?: number;
  label?: string;
}) {
  const [text, setText] = useState(value === null ? "" : String(value));
  const focused = useRef(false);
  // follow outside changes, but never rewrite what is being typed ("0" on the way to "0.5")
  useEffect(() => {
    if (!focused.current) setText(value === null ? "" : String(value));
  }, [value]);
  return (
    <input className="fld-input" type="number" dir="ltr" step={step} min={min} style={{ width }} aria-label={label} title={label}
      value={text}
      onFocus={() => (focused.current = true)}
      onBlur={() => {
        focused.current = false;
        setText(value === null ? "" : String(value));
      }}
      onChange={(e) => {
        setText(e.target.value);
        const s = e.target.value.trim();
        if (s === "") onChange(null);
        else if (Number.isFinite(Number(s))) onChange(Number(s));
      }}
    />
  );
}

const withKey = <V,>(m: Record<string, V>, k: string, v: V | null): Record<string, V> => {
  const out = { ...m };
  if (v === null) delete out[k];
  else out[k] = v;
  return out;
};
const pct = (n: number) => fmtNum(n, { maximumFractionDigits: 2 });
const toMajor = (minor: number | undefined, cur: string) => (minor === undefined ? null : minor / 10 ** currencyDigits(cur));
const toMinor = (major: number | null, cur: string) => (major === null ? null : Math.round(major * 10 ** currencyDigits(cur)));

function normalize(c: ReferralConfig): ReferralConfig {
  return {
    ...c, rates: c.rates ?? {}, maxCounted: c.maxCounted ?? {}, milestones: c.milestones ?? {}, perReferrals: c.perReferrals ?? {},
    perReferralUnits: c.perReferralUnits ?? {}, stepBonus: c.stepBonus ?? { every: 0, percent: 0, maxSteps: 0 }, ceiling: c.ceiling ?? {},
  };
}

function CurrencyCheck({ v, limit }: { v: ReferralCurrencyValue; limit: number }) {
  const ok = v.ok;
  return (
    <div className="card pad" style={{ borderColor: ok ? undefined : "var(--bad-line)" }}>
      <div style={{ display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap" }}>
        <strong style={{ fontSize: 16 }} dir="ltr">{v.currency}</strong>
        <span className={"pill " + (ok ? "pill-approved" : "pill-rejected")} style={{ textTransform: "none" }}>{ok ? t("OK") : t("Refused")}</span>
        {v.earns && (
          <span style={{ color: v.totalPercent <= limit ? "var(--good)" : "var(--bad)", fontWeight: 600 }}>
            {t("Worth {total}% of the payment (limit {limit}%)", { total: pct(v.totalPercent), limit: String(limit) })}
          </span>
        )}
      </div>
      {v.earns && (
        <div className="muted" style={{ display: "flex", gap: 14, flexWrap: "wrap", fontSize: 13, marginTop: 6 }}>
          <span>{t("Rates {rate}% + milestones {milestones}%", { rate: pct(v.ratePercent), milestones: pct(v.milestonePercent) })}</span>
          {(v.stepPercent ?? 0) > 0 && <span>{t("+ per-friends steps {steps}%", { steps: pct(v.stepPercent ?? 0) })}</span>}
          {(v.boostPercent ?? 0) > 0 && (
            <span>{t("+ step bonus {boost}% (at most {steps} steps, a full organization)", { boost: pct(v.boostPercent ?? 0), steps: v.boostSteps ?? 0 })}</span>
          )}
          {v.maxValueMinor !== null && <span>{t("At most {amount} per referral a month", { amount: formatMoney(v.maxValueMinor, v.currency) })}</span>}
          {v.minPaymentMinor !== null && <span>{t("Qualifies from {amount} a month", { amount: formatMoney(v.minPaymentMinor, v.currency) })}</span>}
          {v.maxCountedMinor !== null && <span>{t("Counted up to {amount} a month", { amount: formatMoney(v.maxCountedMinor, v.currency) })}</span>}
        </div>
      )}
      {(v.examples?.length ?? 0) > 0 && (
        <table className="links" style={{ marginTop: 8 }}>
          <thead>
            <tr>
              <th>{t("Friend pays a month")}</th>
              <th>{t("Bonus")}</th>
              <th>{t("Worth")}</th>
            </tr>
          </thead>
          <tbody>
            {v.examples!.map((x) => (
              <tr key={x.monthlyMinor}>
                <td style={{ whiteSpace: "nowrap" }}>{formatMoney(x.monthlyMinor, v.currency)}</td>
                <td>{deltaList(x.deltas) || "—"}</td>
                <td style={{ whiteSpace: "nowrap" }}>{formatMoney(x.valueMinor, v.currency)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {(v.prizes?.length ?? 0) > 0 && (
        <div className="muted" style={{ display: "flex", gap: 14, flexWrap: "wrap", fontSize: 13, marginTop: 6 }}>
          {v.prizes!.map((p) => (
            <span key={p.period + p.place} style={{ color: p.ok ? undefined : "var(--bad)" }}>
              {t("Contest prize {period} #{place} ({multiplier}): {percent}%", {
                period: p.period === "year" ? t("Year") : t("Month"), place: p.place, multiplier: fmtMultiplier(p.multiplier), percent: pct(p.percent),
              })}
            </span>
          ))}
          {v.prizeStacked && (
            <span>{t("Monthly × yearly held at once ({multiplier}): {percent}% — shown, not refused", { multiplier: fmtMultiplier(v.prizeStacked.multiplier), percent: pct(v.prizeStacked.percent) })}</span>
          )}
        </div>
      )}
      {v.problems?.map((p, i) => <div key={"p" + i} className="err" style={{ margin: "8px 0 0" }} dir="ltr">{p}</div>)}
      {v.notes?.map((n, i) => <div key={"n" + i} className="muted" style={{ fontSize: 13, marginTop: 6 }} dir="ltr">ⓘ {n}</div>)}
    </div>
  );
}

export default function ReferralBonusEditor() {
  const confirm = useConfirm();
  const [cfg, setCfg] = useState<ReferralConfig | null>(null);
  const [st, setSt] = useState<ReferralSettings | null>(null);
  const [currencies, setCurrencies] = useState<string[]>([]);
  const [ev, setEv] = useState<ReferralEvaluation | null>(null);
  const [dirty, setDirty] = useState(false);
  const [checking, setChecking] = useState(false);
  const [newCur, setNewCur] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [offerResync, setOfferResync] = useState(false);
  const [resyncing, setResyncing] = useState(false);
  // the contest rules as saved: switching contests on (from this state) needs the rules-review confirmation
  const [savedContests, setSavedContests] = useState<ReferralConfig["contests"]>(undefined);
  const seq = useRef(0);

  function adopt(e: ReferralEvaluation) {
    const c = normalize(e.config);
    const s: ReferralSettings = { enabled: !!e.settings?.enabled, minPayment: e.settings?.minPayment ?? {}, maxValuePercent: e.settings?.maxValuePercent ?? 35 };
    setCfg(c);
    setSavedContests(c.contests);
    setSt(s);
    const cs = new Set([...Object.keys(c.rates), ...Object.keys(c.maxCounted), ...Object.keys(s.minPayment)]);
    setCurrencies(cs.size ? [...cs].sort() : ["USD"]);
    setEv(e);
  }

  useEffect(() => {
    api.adminReferralBonus().then(adopt, (e) => setError(e instanceof Error ? e.message : String(e)));
  }, []);

  // the live value check, after typing pauses
  useEffect(() => {
    if (!dirty || !cfg || !st) return;
    const n = ++seq.current;
    const h = setTimeout(() => {
      setChecking(true);
      api.checkReferralBonus({ config: cfg, settings: st }).then(
        (r) => {
          if (n !== seq.current) return;
          setEv(r);
          setError(null);
        },
        (e) => n === seq.current && setError(e instanceof Error ? e.message : String(e)),
      ).finally(() => n === seq.current && setChecking(false));
    }, 500);
    return () => clearTimeout(h);
  }, [cfg, st, dirty]);

  if (!cfg || !st) {
    return error ? <div className="err">{error}</div> : <div className="card"><div className="empty"><span className="spinner" /> {t("Loading…")}</div></div>;
  }

  const edit = (f: (c: ReferralConfig) => ReferralConfig) => {
    setCfg((c) => (c ? f(c) : c));
    setDirty(true);
    setNotice(null);
    setOfferResync(false);
  };
  const editSt = (f: (s: ReferralSettings) => ReferralSettings) => {
    setSt((s) => (s ? f(s) : s));
    setDirty(true);
    setNotice(null);
    setOfferResync(false);
  };
  const setRate = (cur: string, feat: string, perOne: number | null) =>
    edit((c) => {
      const v = perOne === null ? null : Math.round(perOne * 100);
      const m = withKey(c.rates[cur] ?? {}, feat, v && v > 0 ? v : null);
      return { ...c, rates: withKey(c.rates, cur, Object.keys(m).length ? m : null) };
    });

  function addCurrency() {
    const c = newCur.trim().toUpperCase();
    if (!/^[A-Z]{3}$/.test(c) || currencies.includes(c)) return;
    setCurrencies([...currencies, c].sort());
    setNewCur("");
  }
  function removeCurrency(cur: string) {
    setCurrencies(currencies.filter((c) => c !== cur));
    edit((c) => ({ ...c, rates: withKey(c.rates, cur, null), maxCounted: withKey(c.maxCounted, cur, null) }));
    editSt((s) => ({ ...s, minPayment: withKey(s.minPayment, cur, null) }));
  }

  async function save() {
    if (!cfg || !st) return;
    setSaving(true);
    setError(null);
    setNotice(null);
    setOfferResync(false);
    try {
      const r = await api.saveReferralBonus({ config: cfg, settings: st });
      seq.current++; // a pending check is now stale
      setEv(r);
      setSavedContests(r.config?.contests);
      setCfg((c) => (c?.contests ? { ...c, contests: { ...c.contests, confirmRulesReviewed: false } } : c));
      setDirty(false);
      setNotice(t("Saved. Organizations get the new formula at their next referral event."));
      setOfferResync(true);
    } catch (e) {
      const data = e instanceof ApiError ? (e.data as { evaluation?: ReferralEvaluation } | undefined) : undefined;
      if (data?.evaluation) setEv(data.evaluation);
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  }

  async function resyncAll() {
    if (!(await confirm(resyncConfirm()))) return;
    setResyncing(true);
    setError(null);
    try {
      setNotice(resyncResultText(await api.resyncReferrals()));
      setOfferResync(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setResyncing(false);
    }
  }

  const limit = st.maxValuePercent;
  return (
    <div style={{ display: "grid", gap: 16 }}>
      {error && <div className="err" style={{ margin: 0 }}>{error}</div>}
      {notice && (
        <div className="ok-note" style={{ margin: 0, display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <span>{notice}</span>
          {offerResync && (
            <button className="btn btn-sm btn-ghost" disabled={resyncing} onClick={() => void resyncAll()}>
              {resyncing && <span className="spinner" />} {t("Re-sync all now")}
            </button>
          )}
        </div>
      )}

      <div className="card pad" style={{ display: "grid", gap: 10 }}>
        <div className="chart-head"><h2>{t("Program")}</h2></div>
        <label className="af-check" style={{ display: "flex", gap: 8, alignItems: "center" }}>
          <input type="checkbox" checked={st.enabled} onChange={(e) => editSt((s) => ({ ...s, enabled: e.target.checked }))} />
          {t("The Referral bonus is on (customers see it)")}
        </label>
        <label className="field-row" style={{ justifyContent: "flex-start" }}>
          <span style={{ minWidth: 260 }}>{t("Friends counted at once (slots)")}</span>
          <NumInput value={cfg.maxReferrals} onChange={(v) => edit((c) => ({ ...c, maxReferrals: Math.max(0, Math.round(v ?? 0)) }))} />
        </label>
        <label className="field-row" style={{ justifyContent: "flex-start" }}>
          <span style={{ minWidth: 260 }}>{t("Hold after the first payment, days")}</span>
          <NumInput value={cfg.holdDays} onChange={(v) => edit((c) => ({ ...c, holdDays: Math.max(0, Math.round(v ?? 0)) }))} />
        </label>
        <label className="field-row" style={{ justifyContent: "flex-start" }}>
          <span style={{ minWidth: 260 }}>{t("Most a referral's bonus may be worth, % of the payment")}</span>
          <NumInput value={st.maxValuePercent} onChange={(v) => editSt((s) => ({ ...s, maxValuePercent: Math.min(100, Math.max(0, Math.round(v ?? 0))) }))} />
        </label>
      </div>

      <div className="card pad">
        <div className="chart-head"><h2>{t("Rates")}</h2></div>
        <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>
          {t("Units granted per 1 unit of currency the friend pays a month (annual ÷ 12); up to 2 decimals. Empty = nothing. Amounts are in major units (e.g. 9.90).")}
        </div>
        <div className="table-wrap">
          <table className="links">
            <thead>
              <tr>
                <th>{t("Feature")}</th>
                {currencies.map((c) => (
                  <th key={c} style={{ whiteSpace: "nowrap" }}>
                    <span dir="ltr">{t("per {unit}", { unit: oneUnit(c) })}</span>{" "}
                    <button className="link-btn" title={t("Remove {currency}", { currency: c })} onClick={() => removeCurrency(c)}>✕</button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {RATE_FEATURES.map((f) => (
                <tr key={f}>
                  <td>{featureName(f)}</td>
                  {currencies.map((c) => {
                    const r = cfg.rates[c]?.[f];
                    return (
                      <td key={c}>
                        <NumInput step="0.01" label={`${featureName(f)} · ${c}`} value={r === undefined ? null : r / 100} onChange={(v) => setRate(c, f, v)} />
                      </td>
                    );
                  })}
                </tr>
              ))}
              <tr>
                <td>{t("Minimum payment a month")}</td>
                {currencies.map((c) => (
                  <td key={c}>
                    <NumInput step="0.01" label={`${t("Minimum payment a month")} · ${c}`} value={toMajor(st.minPayment[c], c)}
                      onChange={(v) => editSt((s) => ({ ...s, minPayment: withKey(s.minPayment, c, toMinor(v, c)) }))} />
                  </td>
                ))}
              </tr>
              <tr>
                <td>{t("Counted at most a month, per referral")}</td>
                {currencies.map((c) => (
                  <td key={c}>
                    <NumInput step="0.01" label={`${t("Counted at most a month, per referral")} · ${c}`} value={toMajor(cfg.maxCounted[c], c)}
                      onChange={(v) => edit((x) => ({ ...x, maxCounted: withKey(x.maxCounted, c, toMinor(v, c)) }))} />
                  </td>
                ))}
              </tr>
            </tbody>
          </table>
        </div>
        <div style={{ display: "flex", gap: 8, marginTop: 10, alignItems: "center" }}>
          <input className="fld-input" style={{ width: 110 }} dir="ltr" maxLength={3} placeholder="EUR" value={newCur}
            onChange={(e) => setNewCur(e.target.value.toUpperCase())} onKeyDown={(e) => e.key === "Enter" && addCurrency()} aria-label={t("Currency")} />
          <button className="btn btn-ghost btn-sm" disabled={!/^[A-Z]{3}$/.test(newCur.trim()) || currencies.includes(newCur.trim())} onClick={addCurrency}>
            + {t("Add currency")}
          </button>
        </div>
      </div>

      <div className="card pad" style={{ display: "grid", gap: 16, gridTemplateColumns: "repeat(auto-fit, minmax(280px, 1fr))" }}>
        <div>
          <div className="chart-head"><h2>{t("Milestones")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>{t("Turned on while the organization has at least this many active referrals; 0 = off.")}</div>
          {MILESTONE_FEATURES.map((f) => (
            <label key={f} className="field-row" style={{ marginBottom: 6 }}>
              <span>{featureName(f)}</span>
              <NumInput value={cfg.milestones[f] ?? 0} onChange={(v) => edit((c) => ({ ...c, milestones: withKey(c.milestones, f, v && v > 0 ? Math.round(v) : null) }))} />
            </label>
          ))}
        </div>
        <div>
          <div className="chart-head"><h2>{t("Per friends")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>{t("+units (1 when blank) for every this many active referrals (for features too dear to grant per payment); 0 = off.")}</div>
          {RATE_FEATURES.map((f) => (
            <div key={f} className="field-row" style={{ marginBottom: 6, gap: 6 }}>
              <span>{featureName(f)}</span>
              <NumInput label={t("Every N active referrals")} value={cfg.perReferrals[f] ?? 0} onChange={(v) => edit((c) => ({ ...c, perReferrals: withKey(c.perReferrals, f, v && v > 0 ? Math.round(v) : null) }))} />
              <NumInput label={t("Units per step")} width={70} value={cfg.perReferralUnits?.[f] ?? null} onChange={(v) => edit((c) => ({ ...c, perReferralUnits: withKey(c.perReferralUnits ?? {}, f, v && v > 1 ? Math.round(v) : null) }))} />
            </div>
          ))}
        </div>
        <div>
          <div className="chart-head"><h2>{t("Step bonus")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>
            {t("On the house: the organization's per-payment bonus grows by this percent for every N active referrals. Milestones and per-friends steps are not boosted. Every 0 = off.")}
          </div>
          <label className="field-row" style={{ marginBottom: 6 }}>
            <span>{t("Every N active referrals")}</span>
            <NumInput value={cfg.stepBonus.every} onChange={(v) => edit((c) => ({ ...c, stepBonus: { ...c.stepBonus, every: Math.max(0, Math.round(v ?? 0)) } }))} />
          </label>
          <label className="field-row" style={{ marginBottom: 6 }}>
            <span>{t("Percent per step")}</span>
            <NumInput value={cfg.stepBonus.percent} onChange={(v) => edit((c) => ({ ...c, stepBonus: { ...c.stepBonus, percent: Math.max(0, Math.round(v ?? 0)) } }))} />
          </label>
          <label className="field-row" style={{ marginBottom: 6 }}>
            <span>{t("At most steps (0 = no limit; the slots and the ceiling still bound it)")}</span>
            <NumInput value={cfg.stepBonus.maxSteps} onChange={(v) => edit((c) => ({ ...c, stepBonus: { ...c.stepBonus, maxSteps: Math.max(0, Math.round(v ?? 0)) } }))} />
          </label>
        </div>
        <div>
          <div className="chart-head"><h2>{t("Ceiling")}</h2></div>
          <div className="muted" style={{ fontSize: 13, marginBottom: 8 }}>{t("The most referral bonus an organization may have in total; empty = no ceiling.")}</div>
          {RATE_FEATURES.map((f) => (
            <label key={f} className="field-row" style={{ marginBottom: 6 }}>
              <span>{featureName(f)}</span>
              <NumInput width={110} value={cfg.ceiling[f] ?? null} onChange={(v) => edit((c) => ({ ...c, ceiling: withKey(c.ceiling, f, v === null ? null : Math.max(0, Math.round(v))) }))} />
            </label>
          ))}
        </div>
      </div>

      <ContestRulesEditor value={cfg.contests} saved={savedContests} holdDays={cfg.holdDays} onChange={(x) => edit((c) => ({ ...c, contests: x }))} />

      <div>
        <div style={{ display: "flex", gap: 10, alignItems: "center", marginBottom: 8 }}>
          <h2 style={{ fontSize: 18, margin: 0 }}>{t("Value check")}</h2>
          {checking && <span className="spinner" />}
          {ev && (
            <span className={"pill " + (ev.ok ? "pill-approved" : "pill-rejected")} style={{ textTransform: "none" }}>
              {ev.ok ? t("Can be saved") : t("Would be refused")}
            </span>
          )}
        </div>
        <div style={{ display: "grid", gap: 10 }}>
          {(ev?.currencies ?? []).map((v) => <CurrencyCheck key={v.currency} v={v} limit={limit} />)}
          {ev && (ev.currencies?.length ?? 0) === 0 && <div className="muted">{t("No currencies to check.")}</div>}
        </div>
      </div>

      <div style={{ display: "flex", gap: 10, justifyContent: "flex-end", alignItems: "center" }}>
        {needsRulesConfirmation(cfg.contests, savedContests) && (
          <span className="muted" style={{ fontSize: 13 }}>{t("To switch contests on, confirm the rules review in Contests above.")}</span>
        )}
        <button className="btn btn-primary" disabled={saving || !dirty || needsRulesConfirmation(cfg.contests, savedContests)} onClick={() => void save()}>{saving ? t("Saving…") : t("Save")}</button>
      </div>
    </div>
  );
}
