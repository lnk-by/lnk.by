// Display names for billing enum values (the plans page and the superadmin billing manager).
import type { AdminPaymentQuery, BillingPeriod, Payment, Subscription } from "../api/types";
import { fmtDate, t } from "./i18n";
import { parseMoney } from "./money";

export function paymentKindLabel(kind: Payment["kind"]): string {
  switch (kind) {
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

export function paymentStatusLabel(status: Payment["status"]): string {
  switch (status) {
    case "succeeded":
      return t("Paid");
    case "failed":
      return t("Failed");
    default:
      return t("Pending");
  }
}

export function subscriptionStatusLabel(status: Subscription["status"]): string {
  switch (status) {
    case "active":
      return t("Active");
    case "past_due":
      return t("Past due");
    case "canceled":
      return t("Ended");
    default:
      return t("Trial");
  }
}

// ---- refunds ----

export type RefundState = "full" | "partial";

// refundState: how much of a payment was refunded (null: nothing, or not a refundable payment).
export function refundState(p: { kind: Payment["kind"]; amountMinor: number; refundedMinor?: number }): RefundState | null {
  const done = p.refundedMinor ?? 0;
  if (p.kind === "refund" || done <= 0) return null;
  return done >= p.amountMinor ? "full" : "partial";
}

export function refundStateLabel(s: RefundState): string {
  return s === "full" ? t("Refunded") : t("Partially refunded");
}

// parseMinorAmount("12.5", 2) → 1250: an amount typed in major units with at most `digits` decimals, as
// minor units; null when it isn't one. Exact (no floating point). digits comes from the server
// (payment.MinorDigits), so the UI and the API agree on every currency.
export function parseMinorAmount(text: string, digits: number): number | null {
  const s = text.trim().replace(",", ".");
  if (!/^\d+(\.\d+)?$/.test(s)) return null;
  const [int, frac = ""] = s.split(".");
  if (frac.length > digits) return null;
  const n = Number(int) * 10 ** digits + Number((frac + "0".repeat(digits)).slice(0, digits) || "0");
  return Number.isSafeInteger(n) ? n : null;
}

// minorToInput(1250, 2) → "12.50": minor units as text for an amount field.
export function minorToInput(minor: number, digits: number): string {
  if (digits === 0) return String(minor);
  const s = String(Math.abs(minor)).padStart(digits + 1, "0");
  return (minor < 0 ? "-" : "") + s.slice(0, -digits) + "." + s.slice(-digits);
}

// ---- fixed-term subscriptions ----

type TermFields = Pick<Subscription, "periodsBilled" | "termPeriods" | "termEndsAt" | "termThenPlanName">;

// "Payment 3 of 12 · ends on 1/3/2027 · then Free", or null for a subscription without a term.
export function termText(s: TermFields): string | null {
  if (s.termPeriods === null || s.termEndsAt === null) return null;
  return (
    t("Payment {n} of {total} · ends on {date}", { n: s.periodsBilled, total: s.termPeriods, date: fmtDate(s.termEndsAt) }) +
    " · " +
    t("then {plan}", { plan: s.termThenPlanName ?? t("Free") })
  );
}

// When a term of `total` payments ends, the current period (ending at periodEnd) being payment `billed`:
// the same arithmetic as the server's renewals (calendar months/years in UTC). null for nonsense input.
export function termEnd(periodEnd: string, period: BillingPeriod, billed: number, total: number): Date | null {
  if (!Number.isInteger(billed) || !Number.isInteger(total) || billed < 1 || total < billed) return null;
  const d = new Date(periodEnd);
  for (let i = billed; i < total; i++) {
    if (period === "year") d.setUTCFullYear(d.getUTCFullYear() + 1);
    else d.setUTCMonth(d.getUTCMonth() + 1);
  }
  return d;
}

// ---- the billing manager's filters ----

export interface BillingFilters {
  from: string;
  to: string;
  org: string;
  user: string;
  status: string;
  kind: string;
  provider: string;
  currency: string;
  plan: string;
  min: string; // major units, as typed
  max: string;
}

export const noBillingFilters: BillingFilters = {
  from: "", to: "", org: "", user: "", status: "", kind: "", provider: "", currency: "", plan: "", min: "", max: "",
};

// toQuery turns the typed filters into API parameters: amounts typed in major units become minor units of
// the chosen currency (USD-like two decimals when no currency is chosen). An amount that doesn't parse
// is reported instead of being sent.
export function toQuery(f: BillingFilters): { query: AdminPaymentQuery; badAmount: boolean } {
  const cur = f.currency.trim().toUpperCase();
  const minor = (v: string): string | undefined | null => {
    if (!v.trim()) return undefined;
    const n = parseMoney(v, /^[A-Z]{3}$/.test(cur) ? cur : "USD");
    return n === null ? null : String(n);
  };
  const min = minor(f.min);
  const max = minor(f.max);
  return {
    query: {
      from: f.from || undefined,
      to: f.to || undefined,
      org: f.org.trim() || undefined,
      user: f.user.trim() || undefined,
      status: f.status || undefined,
      kind: f.kind || undefined,
      provider: f.provider.trim() || undefined,
      currency: cur || undefined,
      plan: f.plan || undefined,
      minAmount: min ?? undefined,
      maxAmount: max ?? undefined,
    },
    badAmount: min === null || max === null,
  };
}
