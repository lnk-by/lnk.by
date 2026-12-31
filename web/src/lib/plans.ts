// Plan and billing helpers shared by the plans page and the composer.
import type { NavigateFunction } from "react-router-dom";
import { api } from "../api/client";
import type { BillingPeriod, BillingPreview, PaymentChoice } from "../api/types";
import { session } from "./session";
import { t } from "./i18n";
import { formatMoney } from "./money";

// Ensure the signed-in caller has an active org (create one if they have none).
export async function ensureOrg(): Promise<void> {
  if (session.orgId) return;
  const orgs = await api.listOrganizations();
  const org = orgs[0] ?? (await api.createOrganization(t("My organization")));
  session.setActiveOrg(org.id);
}

export function statsLabel(level: number): string {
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

export function perPeriod(minor: number, currency: string, period: BillingPeriod): string {
  const amount = formatMoney(minor, currency);
  return period === "year" ? t("{price}/yr", { price: amount }) : t("{price}/mo", { price: amount });
}

export function periodName(p: BillingPeriod): string {
  return p === "year" ? t("yearly") : t("monthly");
}

// "Annual · 2 months free" at 17 % (12 × 17 % ≈ 2 months), else "Annual · save N%".
export function annualLabel(discount: number): string {
  if (discount === 17) return t("Annual · 2 months free");
  if (discount > 0) return t("Annual · save {percent}%", { percent: discount });
  return t("Annual");
}

// checkoutChoice carries out a previewed choice. It returns the notice to show, or null when the
// browser is sent to the payment page.
export async function checkoutChoice(preview: BillingPreview, navigate: NavigateFunction, pay?: PaymentChoice): Promise<string | null> {
  const res = await api.billingCheckout(preview.quote.plan, preview.quote.currency, preview.quote.period, pay);
  switch (res.status) {
    case "redirect":
      if (res.url?.startsWith("/")) navigate(res.url);
      else if (res.url) window.location.href = res.url;
      return null;
    case "scheduled":
      return t("The change is scheduled for the end of the current period.");
    case "pending":
      return res.message || t("The payment is being processed.");
    default:
      return t("Your plan has changed.");
  }
}
