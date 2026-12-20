// The quote of a plan choice, line by line, the dialog that confirms it, and the currency / period
// controls (the plans page and the composer).
import type { BillingCatalog, BillingPeriod, BillingPreview, Quote } from "../api/types";
import { useOverlayClose } from "../lib/useOverlayClose";
import { fmtDate, t } from "../lib/i18n";
import { formatMoney } from "../lib/money";
import { annualLabel, periodName } from "../lib/plans";

export function TestBadge() {
  return (
    <span className="pill pill-pending" title={t("No real money is charged: the fake payment provider is active.")}>
      {t("Test payments")}
    </span>
  );
}

// The quote, line by line.
export function QuoteLines({ quote }: { quote: Quote }) {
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

export function QuoteDialog({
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

// The currency switcher (hidden while only one is offered) and the Monthly / Annual toggle.
export function BillingControls({
  catalog,
  period,
  onPeriod,
  onCurrency,
}: {
  catalog: BillingCatalog;
  period: BillingPeriod;
  onPeriod: (p: BillingPeriod) => void;
  onCurrency: (c: string) => void;
}) {
  return (
    <div className="plan-controls">
      {catalog.currencies.length > 1 && (
        <select
          className="currency-select"
          aria-label={t("Currency")}
          value={catalog.currency}
          disabled={catalog.lockedCurrency !== null}
          title={catalog.lockedCurrency ? t("Billed in {currency} · contact support to change", { currency: catalog.lockedCurrency }) : undefined}
          onChange={(e) => onCurrency(e.target.value)}
        >
          {catalog.currencies.map((c) => (
            <option key={c} value={c}>
              {c}
            </option>
          ))}
        </select>
      )}
      <div className="seg" role="group" aria-label={t("Billing period")}>
        <button type="button" aria-pressed={period === "month"} onClick={() => onPeriod("month")}>
          {t("Monthly")}
        </button>
        <button type="button" aria-pressed={period === "year"} onClick={() => onPeriod("year")}>
          {annualLabel(catalog.annualDiscountPercent)}
        </button>
      </div>
    </div>
  );
}
