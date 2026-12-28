// Display names for billing enum values (the plans page and the superadmin billing manager).
import type { AdminPaymentQuery, Payment, Subscription } from "../api/types";
import { t } from "./i18n";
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
