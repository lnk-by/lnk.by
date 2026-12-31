// Additive grants in the UI (docs/REFERRALS.md): an organization's effective entitlements already include
// what the Referral bonus and superadmin grants add (`bonus` by field, `bonusFlags` for on/off fields), so
// a limit is shown as "base + bonus". Plan prices and comparisons never include bonuses.
import type { Entitlements } from "../api/types";
import { fmtNum, t } from "./i18n";

// Entitlement columns (the bonus formula, grants) → field names (entitlements, terms, referral bonuses).
const COLUMN_TO_FIELD: Record<string, string> = {
  max_short_urls: "maxShortURLs",
  max_landing_pages: "maxLandingPages",
  max_campaigns: "maxCampaigns",
  max_routers: "maxRouters",
  max_notification_subscriptions: "maxNotificationSubscriptions",
  max_seats: "maxSeats",
  max_api_tokens: "maxApiTokens",
  max_brand_protections: "maxBrandProtections",
  max_monitored_hosts: "maxMonitoredHosts",
  storage_mb: "storageMb",
  assistant_questions_monthly: "assistantQuestionsMonthly",
  conversions_monthly: "conversionsMonthly",
  custom_keys: "customKeys",
  custom_qr: "customQR",
  qr_stats: "qrStats",
  city_stats: "cityStats",
  link_passwords: "linkPasswords",
  smart_routing: "smartRouting",
  custom_qr_refs: "customQRRefs",
};

/** The field name of an entitlement column or field name (max_short_urls / maxShortURLs → maxShortURLs). */
export const fieldOf = (key: string): string => COLUMN_TO_FIELD[key] ?? key;

/** Numeric features the bonus formula may reward, as columns (docs/REFERRALS.md, "Rewardable capabilities"). */
export const RATE_FEATURES = ["max_short_urls", "max_landing_pages", "max_campaigns", "max_routers", "max_notification_subscriptions",
  "storage_mb", "max_api_tokens", "max_brand_protections", "max_seats", "assistant_questions_monthly", "max_monitored_hosts"];
/** On/off features a milestone may grant, as columns. */
export const MILESTONE_FEATURES = ["custom_keys", "custom_qr", "qr_stats", "city_stats", "link_passwords", "smart_routing", "custom_qr_refs"];

/** The bonus icon, the same everywhere the bonus shows (menu, meters, promos); see components/BonusIcon. */
export const BONUS_ICON = "🎁";
/** Everything a superadmin grant may add to, as columns (entitlement.GrantFeatures). */
export const GRANT_FEATURES: { column: string; bool: boolean }[] = Object.keys(COLUMN_TO_FIELD).map((c) => ({
  column: c,
  bool: MILESTONE_FEATURES.includes(c),
}));

/** A feature's display name (column or field name). A function: labels are translated at call time. */
export function featureName(key: string): string {
  switch (fieldOf(key)) {
    case "maxShortURLs": return t("Short links");
    case "maxLandingPages": return t("Landing pages");
    case "maxCampaigns": return t("Campaigns");
    case "maxRouters": return t("Routers");
    case "maxNotificationSubscriptions": return t("Notification subscriptions");
    case "maxSeats": return t("Members");
    case "maxApiTokens": return t("API tokens");
    case "maxBrandProtections": return t("Brand protections");
    case "maxMonitoredHosts": return t("Monitored hosts");
    case "storageMb": return t("Storage, MB");
    case "assistantQuestionsMonthly": return t("AI assistant questions a month");
    case "conversionsMonthly": return t("Conversions a month");
    case "customKeys": return t("Custom short codes");
    case "customQR": return t("Branded QR (logo)");
    case "qrStats": return t("QR statistics");
    case "cityStats": return t("City statistics");
    case "linkPasswords": return t("Password-protected links");
    case "smartRouting": return t("Smart routing");
    case "customQRRefs": return t("Custom QR refs");
    default: return key;
  }
}

/** "300 short links" — an amount of a numeric feature (column or field name); fractions allowed. */
export function featureCount(key: string, count: number): string {
  switch (fieldOf(key)) {
    case "maxShortURLs": return t("{count} short links", { count });
    case "maxLandingPages": return t("{count} landing pages", { count });
    case "maxCampaigns": return t("{count} campaigns", { count });
    case "maxRouters": return t("{count} routers", { count });
    case "maxNotificationSubscriptions": return t("{count} notification subscriptions", { count });
    case "maxSeats": return t("{count} members", { count });
    case "maxApiTokens": return t("{count} API tokens", { count });
    case "maxBrandProtections": return t("{count} brand protections", { count });
    case "maxMonitoredHosts": return t("{count} monitored hosts", { count });
    case "storageMb": return t("{count} MB of storage", { count });
    case "assistantQuestionsMonthly": return t("{count} assistant questions a month", { count });
    case "conversionsMonthly": return t("{count} conversions a month", { count });
    default: return `${featureName(key)}: ${fmtNum(count)}`;
  }
}

/** "+300 short links, +2 landing pages" for a map of deltas; "" when empty. Order: as RATE_FEATURES, then the rest. */
export function deltaList(deltas: Record<string, number> | null | undefined): string {
  if (!deltas) return "";
  const order = (k: string) => {
    const i = RATE_FEATURES.findIndex((c) => fieldOf(c) === fieldOf(k));
    return i < 0 ? 99 : i;
  };
  return Object.entries(deltas)
    .filter(([, n]) => n > 0)
    .sort(([a], [b]) => order(a) - order(b))
    .map(([k, n]) => "+" + featureCount(k, n))
    .join(", ");
}

export interface LimitParts {
  value: number; // the effective value (plan + bonus)
  base: number; // the plan's (and overrides') value
  bonus: number; // what grants add; 0 when none
  unlimited: boolean;
}

/** Split an effective numeric limit into the plan's part and the bonus. Unlimited (-1) has no bonus part. */
export function limitParts(e: Pick<Entitlements, "bonus"> | object, field: string): LimitParts {
  const rec = e as Record<string, unknown> & { bonus?: Record<string, number> };
  const value = Number(rec[field] ?? 0);
  if (value < 0) return { value, base: value, bonus: 0, unlimited: true };
  const bonus = Math.max(0, Math.min(value, rec.bonus?.[field] ?? 0));
  return { value, base: value - bonus, bonus, unlimited: false };
}

/** "1,000 + 300 bonus", "1,000", or "unlimited". */
export function limitText(e: Pick<Entitlements, "bonus"> | object, field: string): string {
  const p = limitParts(e, field);
  if (p.unlimited) return t("unlimited");
  if (p.bonus === 0) return fmtNum(p.value);
  return t("{base} + {bonus} bonus", { base: p.base, bonus: p.bonus });
}

/** Whether a grant turned this on/off field on. */
export const flagFromBonus = (e: Pick<Entitlements, "bonusFlags">, field: string): boolean => e.bonusFlags?.includes(field) ?? false;

/** Whether the entitlements carry any bonus at all. */
export const hasBonus = (e: Pick<Entitlements, "bonus" | "bonusFlags"> | null | undefined): boolean =>
  !!e && (Object.values(e.bonus ?? {}).some((n) => n > 0) || (e.bonusFlags?.length ?? 0) > 0);

/** "+300 short links, +2 landing pages, Custom short codes" — what grants add to an organization. */
export function bonusSummary(e: Pick<Entitlements, "bonus" | "bonusFlags">): string {
  const parts = [deltaList(e.bonus)].filter(Boolean);
  for (const f of e.bonusFlags ?? []) parts.push(featureName(f));
  return parts.join(", ");
}
