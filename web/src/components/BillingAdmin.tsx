// Superadmin billing editors for the Plan catalog: a plan's prices per currency (with the composed-price
// comparison), the Feature prices tab, and the Billing settings tab. Amounts are typed in major units
// ("19.90") and sent as integer minor units.
import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { BillingSettings, FeatureInfo, FeatureOption, PlanComparison, PlanPrice } from "../api/types";
import { t } from "../lib/i18n";
import { formatMoney, moneyInput, parseMoney } from "../lib/money";

const errMsg = (e: unknown, fallback: string) => (e instanceof Error ? e.message : fallback);

// --- a plan's prices ---

interface PriceRow {
  currency: string;
  monthly: string;
  annual: string; // "" = automatic (12 × monthly less the annual discount)
}

function toRows(prices: PlanPrice[]): PriceRow[] {
  return prices.map((p) => ({
    currency: p.currency,
    monthly: moneyInput(p.monthlyMinor, p.currency),
    annual: p.annualMinor === null ? "" : moneyInput(p.annualMinor, p.currency),
  }));
}

// One line comparing a plan's own monthly price with what its limits cost when composed.
export function ComparisonLine({ cmp, currency }: { cmp: PlanComparison | undefined; currency: string }) {
  if (!cmp || cmp.priceMinor === null) return null;
  const composed = formatMoney(cmp.composed.amountMinor, currency);
  const price = formatMoney(cmp.priceMinor, currency);
  if (cmp.composed.missing.length > 0) {
    return (
      <div className="muted" style={{ fontSize: 12.5 }}>
        {t("Composed: at least {composed} (no feature price covers: {features})", { composed, features: cmp.composed.missing.join(", ") })}
      </div>
    );
  }
  if (cmp.costsMore) {
    return (
      <div className="billing-warn" style={{ fontSize: 12.5 }}>
        {t("Warning: this plan costs {price}, more than composing the same limits ({composed}).", { price, composed })}
      </div>
    );
  }
  return (
    <div className="muted" style={{ fontSize: 12.5 }}>
      {cmp.savingPercent > 0
        ? t("Composed: {composed} · you charge {price} · customers save {percent}%", { composed, price, percent: cmp.savingPercent })
        : t("Composed: {composed} · you charge {price}", { composed, price })}
    </div>
  );
}

export function PlanPricesEditor({
  plan,
  initial,
  comparisons,
  onSaved,
}: {
  plan: number;
  initial: PlanPrice[];
  comparisons: Record<string, PlanComparison | undefined>;
  onSaved: (prices: PlanPrice[]) => void;
}) {
  const [rows, setRows] = useState<PriceRow[]>(() => toRows(initial));
  const [adding, setAdding] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  // Reset when the saved prices change (not on every parent render: that would drop unsaved edits).
  const savedKey = JSON.stringify(initial);
  useEffect(() => setRows(toRows(JSON.parse(savedKey) as PlanPrice[])), [savedKey]);

  const set = (i: number, patch: Partial<PriceRow>) => {
    setSaved(false);
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  };

  function add() {
    const c = adding.trim().toUpperCase();
    if (!/^[A-Z]{3}$/.test(c) || rows.some((r) => r.currency === c)) return;
    setRows((rs) => [...rs, { currency: c, monthly: "", annual: "" }]);
    setAdding("");
  }

  async function save() {
    setErr(null);
    const out: PlanPrice[] = [];
    for (const r of rows) {
      const monthly = parseMoney(r.monthly, r.currency);
      const annual = r.annual.trim() === "" ? null : parseMoney(r.annual, r.currency);
      if (monthly === null || (r.annual.trim() !== "" && annual === null)) {
        setErr(t("Enter amounts like 19.90 ({currency}).", { currency: r.currency }));
        return;
      }
      out.push({ currency: r.currency, monthlyMinor: monthly, annualMinor: annual });
    }
    setBusy(true);
    try {
      const res = await api.setPlanPrices(plan, out);
      onSaved(res);
      setSaved(true);
    } catch (e) {
      setErr(errMsg(e, t("Save failed.")));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div style={{ marginTop: 14 }}>
      <div className="admin-card-head" style={{ marginBottom: 6 }}>
        <strong>{t("Prices")}</strong>
      </div>
      <table className="billing-tbl">
        <thead>
          <tr>
            <th>{t("Currency")}</th>
            <th>{t("Monthly")}</th>
            <th>{t("Annual (empty = automatic)")}</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={r.currency}>
              <td dir="ltr">
                {r.currency}
                <ComparisonLine cmp={comparisons[r.currency]} currency={r.currency} />
              </td>
              <td>
                <input dir="ltr" inputMode="decimal" value={r.monthly} onChange={(e) => set(i, { monthly: e.target.value })} />
              </td>
              <td>
                <input dir="ltr" inputMode="decimal" value={r.annual} onChange={(e) => set(i, { annual: e.target.value })} />
              </td>
              <td>
                <button className="btn btn-ghost btn-sm" onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))} aria-label={t("Remove")}>
                  ✕
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {err && <div className="err" style={{ marginTop: 8 }}>{err}</div>}
      <div className="admin-actions">
        <input
          className="currency-select"
          dir="ltr"
          placeholder={t("e.g. ILS")}
          maxLength={3}
          value={adding}
          onChange={(e) => setAdding(e.target.value.toUpperCase())}
          style={{ width: 90 }}
        />
        <button className="btn btn-ghost btn-sm" onClick={add}>
          {t("Add currency")}
        </button>
        <button className="btn btn-primary btn-sm" disabled={busy} onClick={() => void save()}>
          {busy ? <span className="spinner" /> : t("Save prices")}
        </button>
        {saved && <span className="muted" style={{ alignSelf: "center" }}>{t("Saved.")}</span>}
      </div>
    </div>
  );
}

// --- feature prices ---

// Display names of the composable features (entitlement columns).
export function featureName(f: string): string {
  const names: Record<string, string> = {
    max_short_urls: t("Short links"),
    custom_keys: t("Custom short codes"),
    max_campaigns: t("Campaigns"),
    max_urls_per_campaign: t("Links per campaign"),
    max_ttl_seconds: t("Link lifetime, seconds (0 = unlimited)"),
    stats_level: t("Stats level  (0–3)"),
    stats_history_days: t("Stats history, days"),
    qr_stats: t("QR statistics"),
    city_stats: t("City statistics"),
    smart_routing: t("Smart routing (conditions / transparent)"),
    max_seats: t("Members per organization"),
    max_landing_pages: t("Landing pages"),
    max_routers: t("Routers"),
    form_relay: t("Form relay (forward to external URL)"),
    custom_qr: t("Branded QR (logo)"),
    max_qr_codes_per_link: t("QR codes per short link"),
    custom_qr_refs: t("Custom QR refs"),
    link_passwords: t("Password-protected links"),
    brand_protection: t("Brand protection"),
    max_brand_protections: t("Brand protections"),
    max_api_tokens: t("API tokens"),
    api_token_ttls: t("API token lifetimes"),
    preview_refresh_min_days: t("Fastest link-preview refresh"),
    max_notification_subscriptions: t("Notification subscriptions"),
    audit_days: t("Audit log, days"),
    max_visitor_period_days: t("Longest visitor counting period, days"),
    max_upload_mb: t("Largest upload, MB"),
    storage_mb: t("Storage, MB"),
    assistant_questions_monthly: t("AI assistant questions a month"),
    max_monitored_hosts: t("Monitored hosts"),
    health_check_minutes: t("Health check interval"),
  };
  return names[f] ?? f;
}

function valueHint(kind: FeatureInfo["kind"]): string {
  switch (kind) {
    case "bool":
      return t("true / false");
    case "level":
      return t("0–3");
    case "ttl":
      return t("seconds; 0 = unlimited");
    case "ttls":
      return t("e.g. 30d,90d,365d,never");
    default:
      return t("a number; -1 = unlimited");
  }
}

interface OptionRow {
  value: string;
  label: string;
  prices: Record<string, string>;
}

function FeatureCard({ info, currencies, onSaved }: { info: FeatureInfo; currencies: string[]; onSaved: (f: FeatureInfo) => void }) {
  const toRows = (f: FeatureInfo): OptionRow[] =>
    f.options.map((o) => ({
      value: o.value,
      label: o.label ?? "",
      prices: Object.fromEntries(Object.entries(o.prices).map(([c, m]) => [c, moneyInput(m, c)])),
    }));
  const [rows, setRows] = useState<OptionRow[]>(() => toRows(info));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const cols = Array.from(new Set([...currencies, ...info.options.flatMap((o) => Object.keys(o.prices))]));

  const set = (i: number, patch: Partial<OptionRow>) => {
    setSaved(false);
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  };

  async function save() {
    setErr(null);
    const out: FeatureOption[] = [];
    for (const [i, r] of rows.entries()) {
      const prices: Record<string, number> = {};
      for (const c of cols) {
        const text = (r.prices[c] ?? "").trim();
        if (text === "") continue;
        const m = parseMoney(text, c);
        if (m === null) {
          setErr(t("Enter amounts like 19.90 ({currency}).", { currency: c }));
          return;
        }
        prices[c] = m;
      }
      out.push({ value: r.value.trim(), label: r.label.trim() || null, sort: i, prices });
    }
    setBusy(true);
    try {
      const res = await api.setFeatureOptions(info.feature, out);
      onSaved(res);
      setRows(toRows(res));
      setSaved(true);
    } catch (e) {
      setErr(errMsg(e, t("Save failed.")));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="card admin-card">
      <div className="admin-card-head">
        <strong>{featureName(info.feature)}</strong>{" "}
        <span className="muted mono" dir="ltr" style={{ fontSize: 12 }}>
          {info.feature}
        </span>
        <div className="muted" style={{ fontSize: 12.5, marginTop: 3 }}>
          {t("Values: {hint}. The free option ({value}) must cost 0.", { hint: valueHint(info.kind), value: info.freeValue })}
        </div>
      </div>
      <table className="billing-tbl">
        <thead>
          <tr>
            <th>{t("Value")}</th>
            <th>{t("Label")}</th>
            {cols.map((c) => (
              <th key={c} dir="ltr">
                {t("{currency} / month", { currency: c })}
              </th>
            ))}
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i}>
              <td>
                <input dir="ltr" value={r.value} onChange={(e) => set(i, { value: e.target.value })} />
              </td>
              <td>
                <input value={r.label} onChange={(e) => set(i, { label: e.target.value })} />
              </td>
              {cols.map((c) => (
                <td key={c}>
                  <input
                    dir="ltr"
                    inputMode="decimal"
                    value={r.prices[c] ?? ""}
                    onChange={(e) => set(i, { prices: { ...r.prices, [c]: e.target.value } })}
                  />
                </td>
              ))}
              <td>
                <button className="btn btn-ghost btn-sm" onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))} aria-label={t("Remove")}>
                  ✕
                </button>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length === 0 && <div className="muted" style={{ fontSize: 13, marginTop: 6 }}>{t("No options: this feature isn’t offered in the composer.")}</div>}
      {err && <div className="err" style={{ marginTop: 8 }}>{err}</div>}
      <div className="admin-actions">
        <button
          className="btn btn-ghost btn-sm"
          onClick={() => setRows((rs) => [...rs, { value: rs.length === 0 ? info.freeValue : "", label: "", prices: {} }])}
        >
          {t("Add option")}
        </button>
        <button className="btn btn-primary btn-sm" disabled={busy} onClick={() => void save()}>
          {busy ? <span className="spinner" /> : t("Save")}
        </button>
        {saved && <span className="muted" style={{ alignSelf: "center" }}>{t("Saved.")}</span>}
      </div>
    </div>
  );
}

export function FeaturePricesTab({ currencies }: { currencies: string[] }) {
  const [features, setFeatures] = useState<FeatureInfo[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    api
      .listFeatures()
      .then(setFeatures)
      .catch((e) => setError(errMsg(e, t("Failed to load."))));
  }, []);
  if (error) return <div className="err">{error}</div>;
  if (!features) return <span className="spinner" />;
  return (
    <>
      <div className="sub" style={{ marginBottom: 12 }}>
        {t("What each value of a feature costs per month. A plan built in the composer costs the sum of its options; the plans above show what their limits would cost composed.")}
      </div>
      {features.map((f) => (
        <FeatureCard
          key={f.feature}
          info={f}
          currencies={currencies}
          onSaved={(n) => setFeatures((cur) => (cur ?? []).map((x) => (x.feature === n.feature ? n : x)))}
        />
      ))}
    </>
  );
}

// --- billing settings ---

export function BillingSettingsTab({ onSaved }: { onSaved: (s: BillingSettings) => void }) {
  const [s, setS] = useState<{ annual: string; cap: string; currencies: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  const load = useCallback(async () => {
    try {
      const b = await api.billingSettings();
      setS({ annual: String(b.annualDiscountPercent), cap: b.maxCombinedDiscount === null ? "" : String(b.maxCombinedDiscount), currencies: b.currencies.join(", ") });
    } catch (e) {
      setErr(errMsg(e, t("Failed to load.")));
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  async function save() {
    if (!s) return;
    setErr(null);
    setSaved(false);
    const annual = Number(s.annual);
    const cap = s.cap.trim() === "" ? null : Number(s.cap);
    if (!Number.isInteger(annual) || (cap !== null && !Number.isInteger(cap))) {
      setErr(t("Percentages are whole numbers from 0 to 100."));
      return;
    }
    setBusy(true);
    try {
      const res = await api.setBillingSettings({
        annualDiscountPercent: annual,
        maxCombinedDiscount: cap,
        currencies: s.currencies.split(",").map((c) => c.trim()).filter(Boolean),
      });
      onSaved(res);
      setSaved(true);
    } catch (e) {
      setErr(errMsg(e, t("Save failed.")));
    } finally {
      setBusy(false);
    }
  }

  if (!s) return err ? <div className="err">{err}</div> : <span className="spinner" />;
  return (
    <div className="card admin-card">
      <div className="admin-fields">
        <label className="af">
          <span>{t("Annual billing discount, %")}</span>
          <input type="number" min={0} max={100} value={s.annual} onChange={(e) => setS({ ...s, annual: e.target.value })} />
        </label>
        <label className="af">
          <span>{t("Max combined discount, % (empty = no cap)")}</span>
          <input type="number" min={0} max={100} value={s.cap} onChange={(e) => setS({ ...s, cap: e.target.value })} />
        </label>
        <label className="af">
          <span>{t("Billing currencies (e.g. USD, ILS)")}</span>
          <input type="text" dir="ltr" value={s.currencies} onChange={(e) => setS({ ...s, currencies: e.target.value })} />
        </label>
      </div>
      <div className="muted" style={{ fontSize: 12.5, marginTop: 10 }}>
        {t("17% is shown to customers as “2 months free”. A currency is offered only when every plan has a price in it. The combined cap applies when a personal price and a promo code both apply.")}
      </div>
      {err && <div className="err" style={{ marginTop: 10 }}>{err}</div>}
      <div className="admin-actions">
        <button className="btn btn-primary btn-sm" disabled={busy} onClick={() => void save()}>
          {busy ? <span className="spinner" /> : t("Save")}
        </button>
        {saved && <span className="muted" style={{ alignSelf: "center" }}>{t("Saved.")}</span>}
      </div>
    </div>
  );
}
