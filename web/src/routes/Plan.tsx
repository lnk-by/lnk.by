import { useCallback, useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import { session } from "../lib/session";
import { useSession } from "../lib/useSession";
import { useConfirm } from "../components/Confirm";
import { useOverlayClose } from "../lib/useOverlayClose";
import type {
  BillingCatalog,
  BillingPeriod,
  BillingPreview,
  BillingState,
  CatalogPlan,
  Payment,
  Quote,
  Subscription,
} from "../api/types";
import { fmtDate, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";

// Ensure the signed-in caller has an active org (create one if they have none).
async function ensureOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization(t("My organization")));
  session.setActiveOrg(org.id);
}

function statsLabel(level: number): string {
  switch (level) {
    case 0:
      return t("No analytics");
    case 1:
      return t("Total clicks");
    case 2:
      return t("Daily analytics");
    case 3:
      return t("Hourly + geo analytics");
    default:
      return t("Analytics");
  }
}

function perPeriod(minor: number, currency: string, period: BillingPeriod): string {
  const amount = formatMoney(minor, currency);
  return period === "year" ? t("{price}/yr", { price: amount }) : t("{price}/mo", { price: amount });
}

function periodName(p: BillingPeriod): string {
  return p === "year" ? t("yearly") : t("monthly");
}

// "Annual · 2 months free" at 17 % (12 × 17 % ≈ 2 months), else "Annual · save N%".
function annualLabel(discount: number): string {
  if (discount === 17) return t("Annual · 2 months free");
  if (discount > 0) return t("Annual · save {percent}%", { percent: discount });
  return t("Annual");
}

function TestBadge() {
  return (
    <span className="pill pill-pending" title={t("No real money is charged: the fake payment provider is active.")}>
      {t("Test payments")}
    </span>
  );
}

// The quote, line by line.
function QuoteLines({ quote }: { quote: Quote }) {
  const cur = quote.currency;
  return (
    <table className="quote-lines">
      <tbody>
        {quote.lines.map((l, i) => (
          <tr key={i}>
            <td>
              {l.kind === "list"
                ? quote.period === "year"
                  ? t("List price, 12 months")
                  : t("List price")
                : l.kind === "annual"
                  ? l.percent
                    ? t("Annual discount ({percent}%)", { percent: l.percent })
                    : t("Annual price")
                  : l.kind === "adjustment"
                    ? t("Special price")
                    : l.kind === "promo"
                      ? t("Promo code {code}", { code: l.code ?? "" })
                      : t("Combined discount limit")}
            </td>
            <td className="num">{formatMoney(l.amountMinor, cur, true)}</td>
          </tr>
        ))}
        <tr className="total">
          <td>{quote.period === "year" ? t("Total per year") : t("Total per month")}</td>
          <td className="num">{formatMoney(quote.amountMinor, cur, true)}</td>
        </tr>
      </tbody>
    </table>
  );
}

function QuoteDialog({
  preview,
  test,
  busy,
  onConfirm,
  onClose,
}: {
  preview: BillingPreview;
  test: boolean;
  busy: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const overlay = useOverlayClose(onClose);
  const { quote, change, subscription } = preview;
  const cur = quote.currency;
  const endDate = subscription ? fmtDate(subscription.periodEnd) : "";
  let explain: string;
  let confirmLabel: string;
  switch (change.kind) {
    case "new":
      if (change.chargeMinor === 0) {
        explain = t("The plan changes now. Nothing is charged.");
        confirmLabel = t("Switch plan");
      } else {
        explain =
          quote.period === "year"
            ? t("You pay {amount} now, then every year until you cancel.", { amount: formatMoney(quote.amountMinor, cur, true) })
            : t("You pay {amount} now, then every month until you cancel.", { amount: formatMoney(quote.amountMinor, cur, true) });
        confirmLabel = t("Continue to payment");
      }
      break;
    case "upgrade":
      explain =
        change.chargeMinor === 0
          ? t("The plan changes now. Nothing more is charged for this period.")
          : t("The plan changes now. You pay {amount} for the rest of the current period, charged to your saved payment method.", {
              amount: formatMoney(change.chargeMinor, cur, true),
            });
      confirmLabel = change.chargeMinor === 0 ? t("Upgrade") : t("Pay {amount} and upgrade", { amount: formatMoney(change.chargeMinor, cur, true) });
      break;
    case "downgrade":
      explain = t("The change takes effect on {date}. Until then you keep your current plan.", { date: endDate });
      confirmLabel = t("Schedule the change");
      break;
    default:
      explain = t("You keep your current plan; the scheduled change or cancellation is dropped.");
      confirmLabel = t("Keep current plan");
  }
  return (
    <div className="modal-overlay" {...overlay}>
      <div className="modal confirm-modal quote-modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-modal="true">
        <div className="confirm-body">
          <h2>
            {t("{plan}, {period}", { plan: quote.planName, period: periodName(quote.period) })} {test && change.chargeMinor > 0 && <TestBadge />}
          </h2>
          <QuoteLines quote={quote} />
          {change.creditMinor > 0 && (
            <div className="quote-note">
              {t("Credit for the unused part of the current period: {amount}", { amount: formatMoney(-change.creditMinor, cur, true) })}
            </div>
          )}
          {change.kind === "upgrade" && change.chargeMinor > 0 && (
            <div className="quote-note">
              <strong>{t("Due now: {amount}", { amount: formatMoney(change.chargeMinor, cur, true) })}</strong>
            </div>
          )}
          <p className="confirm-text">{explain}</p>
        </div>
        <div className="confirm-actions">
          <button className="btn btn-ghost" onClick={onClose} disabled={busy}>
            {t("Cancel")}
          </button>
          <button className="btn btn-primary" onClick={onConfirm} disabled={busy}>
            {busy ? <span className="spinner" /> : confirmLabel}
          </button>
        </div>
      </div>
    </div>
  );
}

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

export default function Plan() {
  const { isLoggedIn } = useSession();
  const navigate = useNavigate();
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

  // The result of a return from the payment page.
  useEffect(() => {
    const r = params.get("checkout");
    if (!r) return;
    setNotice(r === "success" ? t("Payment received. Your plan is active.") : t("Payment canceled. Nothing was charged."));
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
      const res = await api.billingCheckout(preview.quote.plan, preview.quote.currency, preview.quote.period);
      setPreview(null);
      switch (res.status) {
        case "redirect":
          if (res.url?.startsWith("/")) navigate(res.url);
          else if (res.url) window.location.href = res.url;
          return;
        case "scheduled":
          setNotice(t("The change is scheduled for the end of the current period."));
          break;
        case "pending":
          setNotice(res.message || t("The payment is being processed."));
          break;
        default:
          setNotice(t("Your plan has changed."));
      }
      await load();
    } catch (e) {
      setPreview(null);
      setError(e instanceof Error ? e.message : t("Couldn't switch plan."));
    } finally {
      setBusy(false);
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

  return (
    <>
      <div className="page-head">
        <div>
          <h1>
            {t("Plan")} {test && <TestBadge />}
          </h1>
          <div className="sub">{t("Pick the plan that fits. Upgrades apply at once; downgrades at the end of the period.")}</div>
        </div>
        {catalog && (
          <div className="plan-controls">
            {catalog.currencies.length > 1 && (
              <select
                className="currency-select"
                aria-label={t("Currency")}
                value={cur}
                disabled={catalog.lockedCurrency !== null}
                title={catalog.lockedCurrency ? t("Billed in {currency} · contact support to change", { currency: catalog.lockedCurrency }) : undefined}
                onChange={(e) => setCurrency(e.target.value)}
              >
                {catalog.currencies.map((c) => (
                  <option key={c} value={c}>
                    {c}
                  </option>
                ))}
              </select>
            )}
            <div className="seg" role="group" aria-label={t("Billing period")}>
              <button type="button" aria-pressed={period === "month"} onClick={() => setPeriod("month")}>
                {t("Monthly")}
              </button>
              <button type="button" aria-pressed={period === "year"} onClick={() => setPeriod("year")}>
                {annualLabel(catalog.annualDiscountPercent)}
              </button>
            </div>
          </div>
        )}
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
        <div className="plan-grid">
          {catalog.plans.map((p) => {
            const isCurrent = currentPlan === p.plan;
            const amount = period === "year" ? p.annualMinor : p.monthlyMinor;
            return (
              <div key={p.plan} className={"plan-card" + (isCurrent ? " current" : "")}>
                {isCurrent && <span className="plan-tag">{t("Current")}</span>}
                <div className="plan-name">{p.name}</div>
                <div className="plan-price">
                  {!p.hasPrice ? "—" : amount === 0 ? t("Free") : perPeriod(amount, cur, period)}
                </div>
                {period === "year" && p.hasPrice && p.annualMinor > 0 && p.annualMinor < p.monthlyMinor * 12 && (
                  <div className="plan-price-note">
                    {t("instead of {price}", { price: formatMoney(p.monthlyMinor * 12, cur) })}
                  </div>
                )}
                <ul className="plan-feats">
                  <li>{p.maxShortURLs < 0 ? t("Unlimited short links") : t("{count} short links", { count: p.maxShortURLs })}</li>
                  <li>{p.maxCampaigns < 0 ? t("Unlimited campaigns") : t("{count} campaigns", { count: p.maxCampaigns })}</li>
                  <li>
                    {p.maxUrlsPerCampaign < 0
                      ? t("Unlimited links / campaign")
                      : t("{count} links / campaign", { count: p.maxUrlsPerCampaign })}
                  </li>
                  <li className={p.customKeys ? "" : "off"}>{p.customKeys ? t("Custom short codes") : t("Random short codes only")}</li>
                  <li>{statsLabel(p.statsLevel)}</li>
                </ul>
                {buttonFor(p)}
              </div>
            );
          })}
        </div>
      )}

      {preview && (
        <QuoteDialog preview={preview} test={test} busy={busy} onConfirm={() => void checkout()} onClose={() => !busy && setPreview(null)} />
      )}
    </>
  );
}
