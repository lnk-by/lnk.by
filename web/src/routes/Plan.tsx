import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { useSession } from "../lib/useSession";
import { useConfirm } from "../components/Confirm";
import { BillingControls, QuoteDialog, TestBadge } from "../components/BillingQuote";
import { checkoutChoice, ensureOrg, perPeriod, periodName, statsLabel } from "../lib/plans";
import type { BillingCatalog, BillingPeriod, BillingPreview, BillingState, CatalogPlan, Payment, Subscription } from "../api/types";
import { fmtDate, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";

function statusText(s: Subscription): string {
  switch (s.status) {
    case "past_due":
      return s.nextRetryAt
        ? t("Payment failed. We’ll try again on {date}.", { date: fmtDate(s.nextRetryAt) })
        : t("Payment failed.");
    case "canceled":
      return t("Ended");
    case "trialing":
      return t("Trial");
    default:
      return s.cancelAtEnd ? t("Ends on {date}", { date: fmtDate(s.periodEnd) }) : t("Renews on {date}", { date: fmtDate(s.periodEnd) });
  }
}

function paymentKind(p: Payment): string {
  switch (p.kind) {
    case "initial":
      return t("First payment");
    case "renewal":
      return t("Renewal");
    case "proration":
      return t("Upgrade");
    default:
      return t("Refund");
  }
}

function paymentStatus(p: Payment): string {
  switch (p.status) {
    case "succeeded":
      return t("Paid");
    case "failed":
      return t("Failed");
    default:
      return t("Pending");
  }
}

function SubscriptionCard({
  state,
  payments,
  superadmin,
  onChanged,
  setError,
}: {
  state: BillingState;
  payments: Payment[];
  superadmin: boolean;
  onChanged: () => void;
  setError: (e: string | null) => void;
}) {
  const confirm = useConfirm();
  const [busy, setBusy] = useState(false);
  const sub = state.subscription;
  const live = sub && (sub.status === "active" || sub.status === "past_due");
  const test = state.provider?.test ?? false;

  async function act(f: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await f();
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Request failed."));
    } finally {
      setBusy(false);
    }
  }

  async function cancel() {
    const ok = await confirm({
      title: t("Cancel the subscription?"),
      body: t("You keep {plan} until {date}. After that the organization moves to the Free plan; nothing is deleted.", {
        plan: sub!.planName,
        date: fmtDate(sub!.periodEnd),
      }),
      confirmLabel: t("Cancel subscription"),
      cancelLabel: t("Keep it"),
      danger: true,
    });
    if (ok) await act(() => api.cancelSubscription());
  }

  if (!live && payments.length === 0 && !(superadmin && test && sub)) return null;
  return (
    <div className="card pad sub-card">
      <div className="sub-card-head">
        <div>
          <div className="sub-card-title">
            {live ? t("Your subscription: {plan}", { plan: sub!.planName }) : t("Your plan: {plan}", { plan: state.planName })}
          </div>
          {live && (
            <div className="muted">
              {perPeriod(sub!.quote.amountMinor, sub!.currency, sub!.period)} · {statusText(sub!)}
            </div>
          )}
          {live && (sub!.pendingPlan !== null || sub!.pendingPeriod !== null) && (
            <div className="muted">
              {t("Changes to {plan} ({period}) on {date}.", {
                plan: sub!.pendingPlanName ?? sub!.planName,
                period: periodName(sub!.pendingPeriod ?? sub!.period),
                date: fmtDate(sub!.periodEnd),
              })}
            </div>
          )}
        </div>
        {live && (
          <div className="sub-card-actions">
            {sub!.cancelAtEnd || sub!.pendingPlan !== null || sub!.pendingPeriod !== null ? (
              <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void act(() => api.resumeSubscription())}>
                {t("Keep current plan")}
              </button>
            ) : (
              <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void cancel()}>
                {t("Cancel subscription")}
              </button>
            )}
          </div>
        )}
      </div>

      {superadmin && test && sub && (
        <div className="sub-card-dev">
          <TestBadge />
          <label className="af-check">
            <input
              type="checkbox"
              checked={state.fakeDeclines ?? false}
              disabled={busy}
              onChange={(e) => void act(() => api.setFakeDeclines(sub.orgId, e.target.checked))}
            />{" "}
            {t("Decline renewals (test)")}
          </label>
          {live && (
            <button className="btn btn-ghost btn-sm" disabled={busy} onClick={() => void act(() => api.fakeRenewNow(sub.orgId))}>
              {sub.status === "past_due" ? t("Retry the payment now (test)") : t("Renew now (test)")}
            </button>
          )}
        </div>
      )}

      {payments.length > 0 && (
        <details className="sub-card-payments">
          <summary>{t("Payments")}</summary>
          <table className="tbl">
            <tbody>
              {payments.map((p) => (
                <tr key={p.id}>
                  <td>{fmtDate(p.createdAt)}</td>
                  <td>
                    {paymentKind(p)} · {p.quote.planName}
                  </td>
                  <td className="num">{formatMoney(p.amountMinor, p.currency, true)}</td>
                  <td title={p.message ?? undefined}>{paymentStatus(p)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </div>
  );
}

// Plans for everyone in a section, cheapest first (plans without a price in this currency last).
function byPrice(a: CatalogPlan, b: CatalogPlan): number {
  if (a.hasPrice !== b.hasPrice) return a.hasPrice ? -1 : 1;
  return a.monthlyMinor - b.monthlyMinor || a.sort - b.sort || a.plan - b.plan;
}

export default function Plan() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
  const confirm = useConfirm();
  const [params, setParams] = useSearchParams();

  const [catalog, setCatalog] = useState<BillingCatalog | null>(null);
  const [state, setState] = useState<BillingState | null>(null);
  const [payments, setPayments] = useState<Payment[]>([]);
  const [superadmin, setSuperadmin] = useState(false);
  const [currency, setCurrency] = useState<string | undefined>(undefined);
  const [period, setPeriod] = useState<BillingPeriod>("month");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [quoting, setQuoting] = useState<number | null>(null);
  const [preview, setPreview] = useState<BillingPreview | null>(null);
  const [busy, setBusy] = useState(false);

  // The result of a return from the payment page, or a note from the composer.
  useEffect(() => {
    const r = params.get("checkout");
    const n = params.get("notice");
    if (!r && !n) return;
    if (r) setNotice(r === "success" ? t("Payment received. Your plan is active.") : t("Payment canceled. Nothing was charged."));
    else if (n === "saved") setNotice(t("Your plan is saved. Choose it below when you are ready."));
    else if (n) setNotice(n);
    setParams({}, { replace: true });
  }, [params, setParams]);

  const load = useCallback(async () => {
    setError(null);
    try {
      if (isLoggedIn) await ensureOrg();
      const cat = await api.billingCatalog(currency);
      setCatalog(cat);
      if (isLoggedIn) {
        const [st, me] = await Promise.all([api.billingState(), api.me()]);
        setState(st);
        setSuperadmin(me.superadmin);
        if (st.subscription && (st.subscription.status === "active" || st.subscription.status === "past_due")) {
          setPeriod((p) => (currency === undefined ? st.subscription!.period : p));
        }
        setPayments(st.subscription !== undefined ? await api.billingPayments().catch(() => []) : []);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Failed to load plans."));
    } finally {
      setLoading(false);
    }
  }, [isLoggedIn, currency]);

  useEffect(() => {
    void load();
  }, [load]);

  const cur = catalog?.currency ?? "USD";
  const test = catalog?.provider?.test ?? false;
  const sub = state?.subscription;
  const live = sub && (sub.status === "active" || sub.status === "past_due") ? sub : null;
  const currentPlan = state?.plan ?? null;
  const currentPrice = catalog?.plans.find((p) => p.plan === currentPlan)?.monthlyMinor ?? 0;
  const isAdmin = state ? state.subscription !== undefined : false; // members don't get the subscription

  // Sections of the page: the main plans, the organization's own, the plan it is on (when it is in
  // neither), and the collapsed "Custom plans".
  const plans = catalog?.plans ?? [];
  const forEveryone = (p: CatalogPlan) => p.audience === "everyone";
  const main = plans.filter((p) => forEveryone(p) && p.section === "main").sort(byPrice);
  const more = plans.filter((p) => forEveryone(p) && p.section === "more").sort(byPrice);
  const own = plans.filter((p) => !forEveryone(p) && p.own);
  const yours = plans.filter((p) => !forEveryone(p) && !p.own && p.plan === currentPlan);
  const moreHasCurrent = more.some((p) => p.plan === currentPlan);

  async function choose(p: CatalogPlan) {
    if (!isLoggedIn) {
      navigate("/login");
      return;
    }
    setQuoting(p.plan);
    setError(null);
    setNotice(null);
    try {
      setPreview(await api.billingQuote(p.plan, cur, period));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Couldn't price this plan."));
    } finally {
      setQuoting(null);
    }
  }

  async function checkout() {
    if (!preview) return;
    setBusy(true);
    setError(null);
    try {
      const note = await checkoutChoice(preview, navigate);
      setPreview(null);
      if (note === null) return;
      setNotice(note);
      await load();
    } catch (e) {
      setPreview(null);
      setError(e instanceof Error ? e.message : t("Couldn't switch plan."));
    } finally {
      setBusy(false);
    }
  }

  async function remove(p: CatalogPlan) {
    const ok = await confirm({
      title: t("Delete this plan?"),
      body: t("“{name}” will be removed from your organization's plans.", { name: p.name }),
      confirmLabel: t("Delete"),
      danger: true,
    });
    if (!ok) return;
    setError(null);
    setNotice(null);
    try {
      await api.deleteComposedPlan(p.plan);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("Delete failed."));
    }
  }

  function buttonFor(p: CatalogPlan) {
    const isCurrent = currentPlan === p.plan && (!live || live.period === period);
    if (isCurrent) {
      return (
        <button className="btn btn-ghost" disabled>
          {t("Current plan")}
        </button>
      );
    }
    if (live && live.pendingPlan === p.plan && (live.pendingPeriod ?? live.period) === period) {
      return (
        <button className="btn btn-ghost" disabled>
          {t("Scheduled")}
        </button>
      );
    }
    const down = currentPlan !== null && (p.monthlyMinor < currentPrice || (live?.period === "year" && period === "month" && p.monthlyMinor <= currentPrice));
    return (
      <button
        className={down ? "btn btn-ghost" : "btn btn-primary"}
        disabled={quoting !== null || busy || !p.hasPrice}
        onClick={() => void choose(p)}
      >
        {quoting === p.plan ? (
          <span className="spinner" />
        ) : !isLoggedIn ? (
          t("Sign in to choose")
        ) : currentPlan === p.plan ? (
          period === "year" ? t("Switch to annual") : t("Switch to monthly")
        ) : down ? (
          t("Downgrade")
        ) : (
          t("Upgrade")
        )}
      </button>
    );
  }

  function card(p: CatalogPlan) {
    const isCurrent = currentPlan === p.plan;
    const amount = period === "year" ? p.annualMinor : p.monthlyMinor;
    const inUse = isCurrent || live?.pendingPlan === p.plan;
    return (
      <div key={p.plan} className={"plan-card" + (isCurrent ? " current" : "")}>
        {isCurrent ? (
          <span className="plan-tag">{t("Current")}</span>
        ) : (
          p.replaces !== undefined && <span className="plan-tag">{t("New version")}</span>
        )}
        <div className="plan-name">{p.name}</div>
        <div className="plan-price">{!p.hasPrice ? "—" : amount === 0 ? t("Free") : perPeriod(amount, cur, period)}</div>
        {period === "year" && p.hasPrice && p.annualMinor > 0 && p.annualMinor < p.monthlyMinor * 12 && (
          <div className="plan-price-note">{t("instead of {price}", { price: formatMoney(p.monthlyMinor * 12, cur) })}</div>
        )}
        <ul className="plan-feats">
          <li>{p.maxShortURLs < 0 ? t("Unlimited short links") : t("{count} short links", { count: p.maxShortURLs })}</li>
          <li>{p.maxCampaigns < 0 ? t("Unlimited campaigns") : t("{count} campaigns", { count: p.maxCampaigns })}</li>
          <li>
            {p.maxUrlsPerCampaign < 0 ? t("Unlimited links / campaign") : t("{count} links / campaign", { count: p.maxUrlsPerCampaign })}
          </li>
          <li className={p.customKeys ? "" : "off"}>{p.customKeys ? t("Custom short codes") : t("Random short codes only")}</li>
          <li>{statsLabel(p.statsLevel)}</li>
        </ul>
        {buttonFor(p)}
        <div className="plan-card-links">
          {p.editable && isAdmin ? (
            <Link to={`/plan/compose?edit=${p.plan}`}>{t("Edit")}</Link>
          ) : (
            <Link to={`/plan/compose?from=${p.plan}`} title={t("Build your own plan starting from these limits")}>
              {t("Customize")}
            </Link>
          )}
          {p.editable && isAdmin && !inUse && (
            <button type="button" className="link-btn" onClick={() => void remove(p)}>
              {t("Delete")}
            </button>
          )}
        </div>
      </div>
    );
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>
            {t("Plan")} {test && <TestBadge />}
          </h1>
          <div className="sub">{t("Pick the plan that fits. Upgrades apply at once; downgrades at the end of the period.")}</div>
        </div>
        {catalog && <BillingControls catalog={catalog} period={period} onPeriod={setPeriod} onCurrency={setCurrency} />}
      </div>

      {error && <div className="err">{error}</div>}
      {notice && <div className="ok-note">{notice}</div>}
      {catalog?.lockedCurrency && catalog.currencies.length > 1 && (
        <div className="muted" style={{ marginBottom: 12 }}>
          {t("Billed in {currency} · contact support to change", { currency: catalog.lockedCurrency })}
        </div>
      )}

      {state && (
        <SubscriptionCard state={state} payments={payments} superadmin={superadmin} onChanged={() => void load()} setError={setError} />
      )}

      {loading || !catalog ? (
        <div className="card">
          <div className="empty">
            <span className="spinner" /> {t("Loading plans…")}
          </div>
        </div>
      ) : (
        <>
          <div className="plan-grid">{main.map(card)}</div>

          {yours.length > 0 && (
            <section className="plan-section">
              <h2>{t("Your plan")}</h2>
              <div className="plan-grid">{yours.map(card)}</div>
            </section>
          )}

          {own.length > 0 && (
            <section className="plan-section">
              <h2>{t("Your organization's plans")}</h2>
              <div className="plan-grid">{own.map(card)}</div>
            </section>
          )}

          {more.length > 0 && (
            <details className="plan-section plan-more" open={moreHasCurrent}>
              <summary>
                {t("Custom plans")} ({more.length})
              </summary>
              <div className="plan-grid">{more.map(card)}</div>
            </details>
          )}

          <section className="plan-section plan-build">
            <div>
              <h2>{t("Build your own")}</h2>
              <div className="muted">{t("Pick exactly the limits you need; the price is the sum of the options.")}</div>
            </div>
            <Link className="btn btn-primary" to="/plan/compose">
              {t("Build your own plan")}
            </Link>
          </section>
        </>
      )}

      {preview && (
        <QuoteDialog preview={preview} test={test} busy={busy} onConfirm={() => void checkout()} onClose={() => !busy && setPreview(null)} />
      )}
    </>
  );
}
