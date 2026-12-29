// Display text for referral records (docs/REFERRALS.md, "Referral statuses"). Functions, not constants:
// the labels are translated in the current UI language.
import type { Referral, ReferralResyncResult, ReferralStatus, ReferralTerms } from "../api/types";
import { deltaList, featureCount, featureName } from "./bonus";
import { fmtDate, fmtNum, t } from "./i18n";
import { currencyDigits, formatMoney } from "./money";
import { stepUnits } from "./usage";

/** Why a referral doesn't qualify, in plain words. */
export function notEligibleReason(reason: string | null): string {
  switch (reason) {
    case "self": return t("that's you");
    case "colleague": return t("invite colleagues to your organization instead");
    case "disposable": return t("disposable email");
    case "existing_account": return t("referrals count for people new to lnk.by");
    case "no_bonus_org": return t("no organization to receive the bonus");
    case "stopped_paying": return t("their plan ended during the hold");
    case "refunded": return t("payment refunded");
    case "other_referral": return t("they came through another referral");
    case "invitee_blocked": return t("the account was blocked");
    default: return reason ?? "";
  }
}

/** The status chip text for one referral. */
export function referralStatusText(r: Pick<Referral, "status" | "reason" | "holdUntil" | "bonus">): string {
  switch (r.status) {
    case "invited": return t("Invited");
    case "signed_up":
      if (r.reason === "below_minimum") return t("Signed up · Paying less than the minimum");
      if (r.reason === "currency") return t("Signed up · Doesn't qualify in this currency");
      return t("Signed up");
    case "on_hold":
      return r.holdUntil ? t("Paying — bonus on {date}", { date: fmtDate(r.holdUntil) }) : t("Paying — bonus soon");
    case "active": {
      const b = deltaList(r.bonus);
      return b ? t("Active: {bonus}", { bonus: b }) : t("Active");
    }
    case "waiting": return t("Waiting for a free slot");
    case "suspended": return t("Paused — friend's plan ended");
    case "ended": return t("Ended");
    case "not_eligible": {
      const why = notEligibleReason(r.reason);
      return why ? t("Doesn't qualify — {reason}", { reason: why }) : t("Doesn't qualify");
    }
    case "revoked": return t("Removed");
    case "expired": return t("Expired");
    case "canceled": return t("Canceled");
    default: return r.status;
  }
}

/** The chip's colour class. */
export function referralStatusPill(s: ReferralStatus): string {
  switch (s) {
    case "active": return "pill-approved";
    case "on_hold":
    case "waiting":
    case "signed_up":
    case "invited":
    case "suspended": return "pill-pending";
    case "not_eligible":
    case "revoked": return "pill-rejected";
    default: return "";
  }
}

export const REFERRAL_STATUSES: ReferralStatus[] = ["invited", "signed_up", "on_hold", "active", "waiting", "suspended", "ended", "not_eligible", "revoked", "expired", "canceled"];
export const REFERRAL_REASONS = ["review", "self", "existing_account", "colleague", "disposable", "no_bonus_org", "below_minimum", "currency", "stopped_paying", "refunded", "invitee_blocked", "superadmin", "org_deleted", "other_referral", "withdrawn"];

/** A short status name (no dates or amounts), for filters. */
export function referralStatusName(s: ReferralStatus): string {
  switch (s) {
    case "invited": return t("Invited");
    case "signed_up": return t("Signed up");
    case "on_hold": return t("On hold");
    case "active": return t("Active");
    case "waiting": return t("Waiting for a free slot");
    case "suspended": return t("Paused");
    case "ended": return t("Ended");
    case "not_eligible": return t("Doesn't qualify");
    case "revoked": return t("Removed");
    case "expired": return t("Expired");
    case "canceled": return t("Canceled");
    default: return s;
  }
}

/** A rate in units per 100 major units, shown per 1 major unit with up to 2 decimals. */
export const perUnit = (ratePer100: number): number => Math.round(ratePer100) / 100;

/** One major unit of a currency, e.g. "$1". */
export const oneUnit = (currency: string): string => formatMoney(10 ** currencyDigits(currency), currency);

/** "10 short links, 0.5 landing pages per $1 a month" for one currency's rates (field names). */
export function ratesSentence(currency: string, rates: Record<string, number>): string {
  const list = Object.entries(rates)
    .filter(([, r]) => r > 0)
    .map(([f, r]) => featureCount(f, perUnit(r)))
    .join(", ");
  return t("{rates} per {unit} a month", { rates: list, unit: oneUnit(currency) });
}

/** The terms as sentences, for the Referral bonus page. */
export function termsSentences(terms: ReferralTerms): string[] {
  const out: string[] = [];
  const currencies = Object.keys(terms.rates).sort();
  if (currencies.length > 0) {
    out.push(t("Each friend who subscribes earns you capacity based on what they pay (annual plans count as a twelfth a month):"));
    for (const c of currencies) {
      const cap = terms.maxCounted?.[c];
      let line = ratesSentence(c, terms.rates[c]);
      if (cap !== undefined && cap > 0) line += " · " + t("counted up to {amount} a month", { amount: formatMoney(cap, c) });
      const min = terms.minPayment?.[c];
      if (min !== undefined && min > 0) line += " · " + t("from {amount} a month", { amount: formatMoney(min, c) });
      out.push("• " + line);
    }
  }
  out.push(t("Up to {count} friends at once.", { count: terms.maxReferrals }));
  out.push(t("The bonus starts {count} days after their first payment and lasts while they pay.", { count: terms.holdDays }));
  const ms = Object.entries(terms.milestones).filter(([, n]) => n > 0).sort((a, b) => a[1] - b[1]);
  for (const [f, n] of ms) out.push(t("With {count} active friends: {feature}.", { count: n, feature: featureName(f) }));
  out.push(...stepSentences(terms));
  return out;
}

/** "+1 API token for every 3 paying friends." per per-referral step, and the step bonus. */
export function stepSentences(terms: Pick<ReferralTerms, "perReferrals" | "perReferralUnits" | "stepBonus">): string[] {
  const out: string[] = [];
  const steps = Object.entries(terms.perReferrals ?? {}).filter(([, n]) => n > 0).sort((a, b) => a[1] - b[1]);
  for (const [f, n] of steps) {
    const units = stepUnits(terms, f);
    out.push(n === 1
      ? t("+{amount} for each paying friend.", { amount: featureCount(f, units) })
      : t("+{amount} for every {every} paying friends.", { amount: featureCount(f, units), every: n }));
  }
  const b = terms.stepBonus;
  if (b && b.every > 0 && b.percent > 0) {
    let line = t("Every {every} paying friends: +{percent}% on your whole bonus, on the house (on the capacity their payments earn).", { every: b.every, percent: b.percent });
    if (b.maxSteps > 0) line += " " + t("Up to +{percent}%.", { percent: b.maxSteps * b.percent });
    out.push(line);
  }
  return out;
}

/** The organization's standing: "Slots used: 3 of 10 · +300 short links, Custom short codes". */
export function standingText(terms: ReferralTerms): string {
  const parts = [t("Slots used: {active} of {max}", { active: fmtNum(terms.active), max: fmtNum(terms.maxReferrals) })];
  const b = deltaList(terms.bonus);
  if (b) parts.push(b);
  for (const f of terms.flags ?? []) parts.push(featureName(f));
  if ((terms.boostPercent ?? 0) > 0) parts.push(t("step bonus +{percent}% included", { percent: terms.boostPercent ?? 0 }));
  return parts.join(" · ");
}

/** The outcome of "Re-sync all organizations" in one line ("Re-synced 12 organizations, 3 changed."). */
export function resyncResultText(r: ReferralResyncResult): string {
  let s = t("Re-synced {count} organizations, {changed} changed.", { count: r.organizations, changed: r.changed });
  if (r.failed > 0) s += " " + t("{count} failed — see the server log.", { count: r.failed });
  return s;
}

/** The confirm dialog before "Re-sync all organizations". */
export function resyncConfirm() {
  return {
    title: t("Re-sync all organizations?"),
    body: t("Every organization's referral bonus is recomputed with the current formula now — rate-based bonuses from each referral's current payment, milestones, steps and the step bonus. Limits may go up or down."),
    confirmLabel: t("Re-sync"),
    cancelLabel: t("Cancel"),
  };
}
