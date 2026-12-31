// Link health monitoring and failover (docs/LINK_HEALTH.md): pure helpers for the Monitored hosts page, the link
// editor's monitoring section and the Links list badges (tested in health.test.ts).
import type { CoverageInfo, HealthCause, HealthState, LinkHealthBadge, MonitoringCoverage, MonitoringQuota } from "../api/types";
import { BONUS_ICON } from "./bonus";
import { t } from "./i18n";

/** The most backup URLs a link may have (linkhealth.MaxBackups). */
export const MAX_BACKUPS = 5;

/** The gift icon: monitored for free because another customer monitors the host. */
export const GIFT_ICON = "🎁";

/** Why a target is down, in words a link owner understands. */
export function causeText(cause: HealthCause | undefined, httpStatus?: number): string {
  switch (cause) {
    case "unreachable": return t("The site can't be reached");
    case "failing": return httpStatus ? t("The site answers with a server error (HTTP {status})", { status: httpStatus }) : t("The site answers with a server error");
    case "gone": return httpStatus ? t("The page no longer exists (HTTP {status})", { status: httpStatus }) : t("The page no longer exists");
    case "unverifiable": return t("The site refuses automated checks — open it yourself to make sure it works");
    default: return "";
  }
}

/** A health state's short label. */
export function stateLabel(s: HealthState): string {
  switch (s) {
    case "up": return t("Working");
    case "down": return t("Broken");
    case "unverifiable": return t("Can't verify");
    default: return t("Checking…");
  }
}

/** The icon next to a link or host: ✅ working, 🛑 broken, ⚠️ can't verify, ⏳ not checked yet. */
export function stateIcon(s: HealthState): string {
  switch (s) {
    case "up": return "✅";
    case "down": return "🛑";
    case "unverifiable": return "⚠️";
    default: return "⏳";
  }
}

/** How a host is monitored, in words: own slot, a gift, on the house. "" when not monitored. */
export function coverageLabel(c: MonitoringCoverage): string {
  switch (c) {
    case "own": return t("Monitored");
    case "gift": return `${GIFT_ICON} ${t("Monitored for free — on us")}`;
    case "house": return `${GIFT_ICON} ${t("Monitored for free — on us")}`;
    default: return "";
  }
}

/** "every 15 min" / "every hour" for a check interval in minutes. */
export function intervalText(minutes: number): string {
  if (minutes >= 60 && minutes % 60 === 0) {
    const h = minutes / 60;
    return h === 1 ? t("every hour") : t("every {count} hours", { count: h });
  }
  return t("every {count} min", { count: minutes });
}

/** "2 of 3 hosts" (+ the 🎁 bonus part) for the quota line; "unlimited" when -1. */
export function quotaText(q: MonitoringQuota): string {
  if (q.limit < 0) return t("{count} monitored hosts · unlimited", { count: q.used });
  const base = t("{used} of {limit} monitored hosts", { used: q.used, limit: q.limit });
  return q.bonus > 0 ? `${base} (${BONUS_ICON} ${t("{count} bonus", { count: q.bonus })})` : base;
}

/** What the link editor's monitoring checkbox may do for a target, from its coverage. */
export type MonitorChoice =
  | { kind: "none" } // not a monitorable web target (a page, a router, a private address)
  | { kind: "covered"; coverage: MonitoringCoverage } // already monitored: no slot needed
  | { kind: "slot" } // a free slot: the checkbox takes it
  | { kind: "full" } // every slot taken (or none on the plan): upgrade or invite a friend
  | { kind: "overQuota" }; // the organization's slot for the host is over the quota (a downgrade)

export function monitorChoice(c: CoverageInfo | null | undefined): MonitorChoice {
  if (!c || !c.monitorable || !c.host) return { kind: "none" };
  if (c.coverage) return { kind: "covered", coverage: c.coverage };
  if (c.overQuota) return { kind: "overQuota" };
  if (!c.entitled || !c.quota.slotFree) return { kind: "full" };
  return { kind: "slot" };
}

/** The backups to save: trimmed, non-empty, distinct, not the target itself. */
export function cleanBackups(list: string[], target: string): string[] {
  const seen = new Set<string>([target.trim()]);
  const out: string[] = [];
  for (const raw of list) {
    const v = raw.trim();
    if (!v || seen.has(v)) continue;
    seen.add(v);
    out.push(v);
  }
  return out;
}

/** A backup URL problem shown before saving ("" when fine): only http(s) addresses. */
export function backupError(url: string): string {
  const v = url.trim();
  if (!v) return "";
  try {
    const u = new URL(v);
    if (u.protocol !== "http:" && u.protocol !== "https:") return t("A backup must be a web address (http or https)");
    return "";
  } catch {
    return t("Not a valid URL");
  }
}

/** Badges by link key, for the Links list. */
export function badgeMap(list: LinkHealthBadge[]): Record<string, LinkHealthBadge> {
  const m: Record<string, LinkHealthBadge> = {};
  for (const b of list) m[b.key] = b;
  return m;
}

/** Whether a link counts as broken for the Links list filter (down; can't-verify ones too, they need a look). */
export const isBroken = (b: LinkHealthBadge | undefined): boolean => !!b && (b.status === "down" || b.status === "unverifiable");

/** The badge's tooltip: state, cause and what visitors get. */
export function badgeTitle(b: LinkHealthBadge): string {
  const parts = [stateLabel(b.status)];
  const why = causeText(b.cause);
  if (why && b.status !== "up") parts.push(why);
  if (b.failover) parts.push(t("Visitors are sent to a backup or see a “temporarily unavailable” page"));
  if (b.coverage === "gift" || b.coverage === "house") parts.push(t("Monitored for free — on us"));
  return parts.join(" · ");
}
