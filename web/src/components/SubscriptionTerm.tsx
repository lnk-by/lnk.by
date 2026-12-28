// Superadmin: a fixed term on an organization's subscription (docs/BILLING.md, "Fixed-term subscriptions") —
// N payments of the subscription's period, then it ends and the organization moves to a free plan.
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { AdminSubscription, Plan } from "../api/types";
import { fmtDate, t } from "../lib/i18n";
import { termEnd, termText } from "../lib/billing";

export default function SubscriptionTerm({
  sub,
  plans,
  onSaved,
}: {
  sub: AdminSubscription;
  plans: Plan[];
  onSaved: (s: AdminSubscription) => void;
}) {
  const [total, setTotal] = useState("");
  const [billed, setBilled] = useState("");
  const [then, setThen] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setTotal(String(sub.termPeriods ?? Math.max(12, sub.periodsBilled)));
    setBilled(String(sub.periodsBilled));
    setThen(sub.termThenPlan === null ? "" : String(sub.termThenPlan));
    setError(null);
  }, [sub]);

  if (sub.status !== "active" && sub.status !== "past_due") return null;

  const n = Number(total);
  const b = Number(billed);
  const end = termEnd(sub.periodEnd, sub.period, b, n);
  // a term may only be followed by a free plan (the server checks the price in the subscription's currency)
  const freePlans = plans.filter((p) => p.plan !== 0 && p.priceCents === 0);

  async function run(f: () => Promise<{ subscription: AdminSubscription }>) {
    setBusy(true);
    setError(null);
    try {
      onSaved((await f()).subscription);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Request failed."));
    } finally {
      setBusy(false);
    }
  }

  const current = termText(sub);
  return (
    <div className="card pad" style={{ marginBottom: 16 }}>
      <div style={{ display: "flex", gap: 10, alignItems: "baseline", flexWrap: "wrap" }}>
        <strong>{t("Fixed term")}</strong>
        <span className="muted" style={{ fontSize: 13.5 }}>
          {current ?? t("None: renews until cancelled.")}
        </span>
      </div>
      <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap", marginTop: 8, fontSize: 13.5 }}>
        <label>
          {t("Payments in the term")}{" "}
          <input className="filter-select" type="number" min={1} max={1200} style={{ width: 80 }} value={total} onChange={(e) => setTotal(e.target.value)} />
        </label>
        <label>
          {t("Current payment")}{" "}
          <input className="filter-select" type="number" min={1} style={{ width: 70 }} value={billed} onChange={(e) => setBilled(e.target.value)} />
        </label>
        <label>
          {t("Then")}{" "}
          <select className="filter-select" value={then} onChange={(e) => setThen(e.target.value)}>
            <option value="">{t("Free")}</option>
            {freePlans.map((p) => (
              <option key={p.plan} value={String(p.plan)}>{p.name}</option>
            ))}
          </select>
        </label>
        <span className="muted">{end ? t("Ends on {date}", { date: fmtDate(end) }) : t("The term must include the current payment.")}</span>
        <button
          className="btn btn-primary btn-sm"
          disabled={busy || !end}
          onClick={() => void run(() => api.setSubscriptionTerm(sub.orgId, { termPeriods: n, periodsBilled: b, thenPlan: then === "" ? null : Number(then) }))}
        >
          {sub.termPeriods === null ? t("Set term") : t("Save term")}
        </button>
        {sub.termPeriods !== null && (
          <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void run(() => api.removeSubscriptionTerm(sub.orgId))}>
            {t("Remove term")}
          </button>
        )}
      </div>
      {error && <div className="err" style={{ marginTop: 6 }}>{error}</div>}
    </div>
  );
}
