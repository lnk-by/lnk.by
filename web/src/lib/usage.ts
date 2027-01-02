// Usage meters (docs/USAGE.md): "2 of 5 campaigns" with Upgrade / Invite-a-friend buttons. The rules live
// here (pure functions, tested in usage.test.ts); components/UsageMeter.tsx draws them.
//
// Honesty rule: the invite button and the hint line appear only for a feature the CURRENT referral formula
// rewards (a rate above 0 in some currency, a milestone, or a per-referral step), and only while the
// program is on. Never promise what the formula won't give.
import type { ReferralTerms, UsageField, UsageMeter } from "../api/types";
import { featureCount, featureName, fieldOf } from "./bonus";
import { fmtNum, t } from "./i18n";
import { formatMoney, currencyDigits } from "./money";

/** Share used, 0..100 (rounded down); null when unlimited. A zero limit counts as full. */
export function usedPct(m: Pick<UsageMeter, "used" | "limit">): number | null {
  if (m.limit < 0) return null;
  if (m.limit === 0) return 100;
  return Math.min(100, Math.floor((m.used / m.limit) * 100));
}

/** Nothing more can be created (a zero limit = not on the plan at all). */
export const isFull = (m: Pick<UsageMeter, "used" | "limit">): boolean => m.limit >= 0 && m.used >= m.limit;

/** The meter's colour: amber from 80 %, red when full. */
export function meterLevel(m: Pick<UsageMeter, "used" | "limit">): "ok" | "warn" | "full" {
  if (isFull(m)) return "full";
  const p = usedPct(m);
  return p !== null && p >= 80 ? "warn" : "ok";
}

/** The fields the current formula rewards (a rate > 0 in some currency, a milestone or a per-referral step); empty while off. */
export function rewardableFields(terms: Pick<ReferralTerms, "enabled" | "rates" | "milestones" | "perReferrals"> | null | undefined): Set<string> {
  const out = new Set<string>();
  if (!terms || !terms.enabled) return out;
  for (const rates of Object.values(terms.rates ?? {})) {
    for (const [f, r] of Object.entries(rates)) if (r > 0) out.add(fieldOf(f));
  }
  for (const [f, n] of Object.entries(terms.milestones ?? {})) if (n > 0) out.add(fieldOf(f));
  for (const [f, n] of Object.entries(terms.perReferrals ?? {})) if (n > 0) out.add(fieldOf(f));
  return out;
}

export interface MeterActions {
  /** show anything at all (the threshold is reached, or the limit is full) */
  show: boolean;
  upgrade: boolean;
  invite: boolean;
  /** a plain member: "Ask an admin of {org} to upgrade" instead of buttons */
  askAdmin: boolean;
}

const NONE: MeterActions = { show: false, upgrade: false, invite: false, askAdmin: false };

/**
 * What a meter offers. Buttons from `thresholdPct` used (0 = always) and always when full; never for an
 * unlimited limit. Only admins pay or earn; Invite only for a feature the formula rewards.
 */
export function meterActions(opts: {
  meter: Pick<UsageMeter, "used" | "limit">;
  field: string;
  thresholdPct: number;
  isAdmin: boolean;
  rewardable: Set<string>;
}): MeterActions {
  const { meter, field, isAdmin, rewardable } = opts;
  const pct = usedPct(meter);
  if (pct === null) return NONE;
  const threshold = Math.max(0, Math.min(100, opts.thresholdPct || 0));
  if (!isFull(meter) && pct < threshold) return NONE;
  if (!isAdmin) return { show: true, upgrade: false, invite: false, askAdmin: true };
  return { show: true, upgrade: true, invite: rewardable.has(fieldOf(field)), askAdmin: false };
}

/** Actions for a locked on/off feature or a refused create: Upgrade always (admins), Invite when rewarded. */
export function lockedActions(field: string | null, isAdmin: boolean, rewardable: Set<string>): MeterActions {
  if (!isAdmin) return { show: true, upgrade: false, invite: false, askAdmin: true };
  return { show: true, upgrade: true, invite: field !== null && rewardable.has(fieldOf(field)), askAdmin: false };
}

/** "3.2 MB", "1.5 GB" for a size in bytes. */
export function fmtBytes(n: number): string {
  const mb = n / (1024 * 1024);
  if (mb >= 1024) return `${fmtNum(Math.round((mb / 1024) * 10) / 10)} GB`;
  if (mb >= 10) return `${fmtNum(Math.round(mb))} MB`;
  return `${fmtNum(Math.round(mb * 10) / 10)} MB`;
}

const fmtMB = (mb: number): string => (mb >= 1024 ? `${fmtNum(Math.round((mb / 1024) * 10) / 10)} GB` : `${fmtNum(mb)} MB`);

/** "2 of 5 campaigns", "3 short links · unlimited", "1.2 MB of 100 MB storage". */
export function meterLabel(field: UsageField | "maxUrlsPerCampaign", m: UsageMeter): string {
  if (field === "storageMb") {
    const used = m.usedBytes !== undefined ? fmtBytes(m.usedBytes) : fmtMB(m.used);
    return m.limit < 0 ? t("{used} of storage · unlimited", { used }) : t("{used} of {limit} storage", { used, limit: fmtMB(m.limit) });
  }
  const used = m.used;
  if (m.limit < 0) {
    switch (field) {
      case "maxShortURLs": return t("{count} short links · unlimited", { count: used });
      case "maxCampaigns": return t("{count} campaigns · unlimited", { count: used });
      case "maxLandingPages": return t("{count} landing pages · unlimited", { count: used });
      case "maxRouters": return t("{count} routers · unlimited", { count: used });
      case "maxApiTokens": return t("{count} API tokens · unlimited", { count: used });
      case "maxSeats": return t("{count} members · unlimited", { count: used });
      case "maxNotificationSubscriptions": return t("{count} notification subscriptions · unlimited", { count: used });
      case "maxBrandProtections": return t("{count} brand protections · unlimited", { count: used });
      case "maxMonitoredHosts": return t("{count} monitored hosts · unlimited", { count: used });
      case "maxUrlsPerCampaign": return t("{count} links in this campaign · unlimited", { count: used });
      case "assistantQuestionsMonthly": return t("{count} assistant questions this month · unlimited", { count: used });
      case "conversionsMonthly": return t("{count} conversions this month · unlimited", { count: used });
    }
  }
  if (m.limit === 0 && used === 0) return t("{feature}: not on your plan", { feature: featureName(field === "maxUrlsPerCampaign" ? "maxShortURLs" : field) });
  const limit = m.limit;
  switch (field) {
    case "maxShortURLs": return t("{used} of {limit} short links", { used, limit });
    case "maxCampaigns": return t("{used} of {limit} campaigns", { used, limit });
    case "maxLandingPages": return t("{used} of {limit} landing pages", { used, limit });
    case "maxRouters": return t("{used} of {limit} routers", { used, limit });
    case "maxApiTokens": return t("{used} of {limit} API tokens", { used, limit });
    case "maxSeats": return t("{used} of {limit} members (incl. pending invitations)", { used, limit });
    case "maxNotificationSubscriptions": return t("{used} of {limit} notification subscriptions", { used, limit });
    case "maxBrandProtections": return t("{used} of {limit} brand protections", { used, limit });
    case "maxMonitoredHosts": return t("{used} of {limit} monitored hosts", { used, limit });
    case "maxUrlsPerCampaign": return t("{used} of {limit} links in this campaign", { used, limit });
    case "assistantQuestionsMonthly": return t("{used} of {limit} assistant questions this month", { used, limit });
    case "conversionsMonthly": return t("{used} of {limit} conversions this month", { used, limit });
  }
  return `${fmtNum(used)} / ${fmtNum(limit)}`;
}

/** What one per-friends step of a feature adds (perReferralUnits, default 1). */
export function stepUnits(terms: Pick<ReferralTerms, "perReferralUnits"> | null | undefined, field: string): number {
  const f = fieldOf(field);
  const u = Object.entries(terms?.perReferralUnits ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0;
  return u > 0 ? u : 1;
}

/** The currency the hints are given in: USD when it earns, else the first that does. */
export function hintCurrency(terms: Pick<ReferralTerms, "rates">): string | null {
  const curs = Object.keys(terms.rates ?? {}).sort();
  if (curs.includes("USD")) return "USD";
  return curs[0] ?? null;
}

/**
 * How a friend raises this feature, from the real formula: "+10 per $1 a friend pays a month",
 * "+1 for every $20 a friend pays a month", "with 3 paying friends"; null when not rewarded.
 */
export function rewardHint(terms: ReferralTerms | null | undefined, field: string): string | null {
  if (!terms || !terms.enabled) return null;
  const f = fieldOf(field);
  const cur = hintCurrency(terms);
  const rate = cur ? Object.entries(terms.rates[cur] ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0 : 0;
  if (cur && rate > 0) {
    const perUnit = rate / 100; // units per 1 major unit
    if (perUnit >= 1) {
      const n = Math.floor(perUnit * 100) / 100;
      return f === "storageMb"
        ? t("+{count} MB for each {unit} a friend pays a month", { count: n, unit: formatMoney(10 ** currencyDigits(cur), cur) })
        : t("+{count} for each {unit} a friend pays a month", { count: n, unit: formatMoney(10 ** currencyDigits(cur), cur) });
    }
    const major = Math.ceil(100 / rate); // major units for one unit of the feature
    return f === "storageMb"
      ? t("+1 MB for every {amount} a friend pays a month", { amount: formatMoney(major * 10 ** currencyDigits(cur), cur) })
      : t("+1 for every {amount} a friend pays a month", { amount: formatMoney(major * 10 ** currencyDigits(cur), cur) });
  }
  const every = Object.entries(terms.perReferrals ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0;
  const units = stepUnits(terms, f);
  if (every === 1) return t("+{units} for each paying friend", { units });
  if (every > 1) return t("+{units} for every {every} paying friends", { units, every });
  const at = Object.entries(terms.milestones ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0;
  if (at > 0) return t("free with {count} paying friends", { count: at });
  return null;
}

/**
 * The always-visible line under a meter or a locked feature, from the real formula, naming the feature:
 * "+10 short links per $1 your friends pay a month", "+1 router for every $20 your friends pay a month",
 * "+1 API token for every 3 paying friends", "Password-protected links with 1 paying friend"; null when
 * the formula doesn't reward it (or the program is off). The caller adds the bonus icon.
 */
export function rewardLine(terms: ReferralTerms | null | undefined, field: string): string | null {
  if (!terms || !terms.enabled) return null;
  const f = fieldOf(field);
  const cur = hintCurrency(terms);
  const rate = cur ? Object.entries(terms.rates[cur] ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0 : 0;
  if (cur && rate > 0) {
    const unit = 10 ** currencyDigits(cur);
    const perUnit = rate / 100;
    if (perUnit >= 1) {
      return t("+{amount} per {unit} your friends pay a month", { amount: featureCount(f, Math.floor(perUnit * 100) / 100), unit: formatMoney(unit, cur) });
    }
    return t("+{amount} for every {money} your friends pay a month", { amount: featureCount(f, 1), money: formatMoney(Math.ceil(100 / rate) * unit, cur) });
  }
  const every = Object.entries(terms.perReferrals ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0;
  const units = stepUnits(terms, f);
  if (every === 1) return t("+{amount} for each paying friend", { amount: featureCount(f, units) });
  if (every > 1) return t("+{amount} for every {every} paying friends", { amount: featureCount(f, units), every });
  const at = Object.entries(terms.milestones ?? {}).find(([k]) => fieldOf(k) === f)?.[1] ?? 0;
  if (at > 0) return t("{feature} with {count} paying friends", { feature: featureName(f), count: at });
  return null;
}

/**
 * The step bonus ahead of an organization: "3 more paying friends to +25% on your whole bonus", or null
 * when it's off or out of reach (the most steps reached, or the next step needs more friends than the cap).
 */
export function nextStepText(terms: ReferralTerms | null | undefined): string | null {
  const b = terms?.stepBonus;
  if (!terms || !terms.enabled || !b || b.every <= 0 || b.percent <= 0) return null;
  const steps = Math.floor(terms.active / b.every);
  if (b.maxSteps > 0 && steps >= b.maxSteps) return null;
  const next = (steps + 1) * b.every;
  if (next > terms.maxReferrals) return null;
  return t("{count} more paying friends to +{percent}% on your whole bonus", { count: next - terms.active, percent: (steps + 1) * b.percent });
}

/** The rewardable features among `fields`, as display names: "Short links, Landing pages, Routers". */
export function rewardableNames(terms: ReferralTerms | null | undefined, fields: string[]): string[] {
  const r = rewardableFields(terms);
  const seen = new Set<string>();
  const out: string[] = [];
  for (const f of fields) {
    const k = fieldOf(f);
    if (r.has(k) && !seen.has(k)) {
      seen.add(k);
      out.push(featureName(k));
    }
  }
  return out;
}

/**
 * The feature a refused create was about, from the API's limit messages ("campaign quota of 10 reached for
 * plan 1", "a custom short code is not available on plan 0", "storage full: …"); null for anything else.
 */
export function limitErrorField(message: string | null | undefined): string | null {
  if (!message) return null;
  const m = message.toLowerCase();
  const rules: [RegExp, string][] = [
    [/per-campaign quota/, "maxUrlsPerCampaign"],
    [/short-url quota/, "maxShortURLs"],
    [/campaign quota/, "maxCampaigns"],
    [/landing-page quota/, "maxLandingPages"],
    [/router quota/, "maxRouters"],
    [/api tokens? quota|api tokens are not included|api access is not included/, "maxApiTokens"],
    [/seat limit/, "maxSeats"],
    [/notification subscription quota/, "maxNotificationSubscriptions"],
    [/protected-entry quota/, "maxBrandProtections"],
    [/monitored host quota|link monitoring is not available/, "maxMonitoredHosts"],
    [/storage full/, "storageMb"],
    [/assistant question quota|ai assistant is not available/, "assistantQuestionsMonthly"],
    [/conversion quota|conversion tracking is not available/, "conversionsMonthly"],
    [/qr codes per link quota/, "maxQRCodesPerLink"],
    [/choosing a qr code's ref is not included/, "customQRRefs"],
    [/conditional\/transparent routing is not available/, "smartRouting"],
    [/brand protection is not available/, "brandProtection"],
    [/custom short code is not available/, "customKeys"],
    [/branded qr .*not available/, "customQR"],
    [/password.*not available/, "linkPasswords"],
    [/city statistics are not available/, "cityStats"],
  ];
  for (const [re, field] of rules) if (re.test(m)) return field;
  return null;
}

const PROMO_KEY = "lnkby.referralPromoDismissed";

/** Whether the Plan screen's referral promo was dismissed in this browser. */
export function promoDismissed(): boolean {
  try {
    return localStorage.getItem(PROMO_KEY) === "1";
  } catch {
    return false;
  }
}

export function dismissPromo(): void {
  try {
    localStorage.setItem(PROMO_KEY, "1");
  } catch {
    /* private mode: shown again next time */
  }
}
