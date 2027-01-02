// The in-app inbox (docs/INBOX.md): pure helpers for the bell and the /inbox page (tested in inbox.test.ts).
//
// The server stores English title/body (they also go to Slack/Teams) plus the message's parameters; here the
// known alert types are rendered from the parameters in the UI language, anything else falls back to the
// stored English text.
import type { HealthCause, InboxItem, InboxSeverity, UsageField } from "../api/types";
import { fieldOf } from "./bonus";
import { fmtDate, fmtRelative, t } from "./i18n";
import { requestInboxText } from "./requests";
import { meterLabel } from "./usage";
import { causeText } from "./health";

/** How often the bell asks for the unread count while the tab is visible. */
export const POLL_MS = 60_000;

/** Severity icon: never colour alone (the icon and the label carry the meaning). */
export function severityIcon(s: InboxSeverity): string {
  return s === "problem" ? "🛑" : s === "warning" ? "⚠️" : "ℹ️";
}

export function severityLabel(s: InboxSeverity): string {
  return s === "problem" ? t("Problem") : s === "warning" ? t("Warning") : t("Info");
}

/** The bell's badge: "" for none, "99+" past 99. */
export function badgeText(n: number): string {
  if (!n || n < 0) return "";
  return n > 99 ? "99+" : String(n);
}

/** The name of an alert type (mutes, filters). */
export function alertTypeName(source: string): string {
  switch (source) {
    case "router.dead_target": return t("Routes pointing to dead links");
    case "router.unreachable_rule": return t("Route rules that never match");
    case "router.split_over_100": return t("Traffic shares over 100%");
    case "router.loop": return t("Route loops");
    case "usage.high": return t("Usage at 80% of a limit");
    case "usage.full": return t("Usage limit reached");
    case "link.click_limit_reached": return t("Link click limit reached");
    case "links.expiring": return t("Links expiring soon");
    case "preview.failing": return t("Link previews failing");
    case "api_token.expiring": return t("API tokens expiring soon");
    case "billing.past_due": return t("Payment failed");
    case "billing.cancel_at_end": return t("Subscription ending");
    case "billing.term_ending": return t("Fixed term ending");
    case "link.target_down": return t("Broken links");
    case "link.target_unverifiable": return t("Links that can't be checked");
    case "health.bonus_slot": return t("Monitored host earned");
    case "health.monitoring_stopped": return t("Free monitoring stopped");
    case "announcement": return t("Announcements");
    case "request.created": return t("New requests");
    case "request.commented": return t("Comments on requests");
    case "request.decided": return t("Decisions on requests");
    case "request.expired": return t("Expired requests");
    default: return source;
  }
}

const str = (v: unknown): string => (typeof v === "string" ? v : v == null ? "" : String(v));
const num = (v: unknown): number => (typeof v === "number" ? v : Number(v) || 0);

const whyLabel = (why: string): string =>
  why === "expired" ? t("expired") : why === "cancelled" ? t("cancelled") : t("deleted");

/** "abc (expired), a deleted link" from a router.dead_target's params. */
function deadLinks(p: Record<string, unknown>): string {
  const dead = Array.isArray(p.dead) ? (p.dead as { key?: string; why?: string }[]) : null;
  if (!dead) return str(p.links);
  return dead.map((d) => (d.key ? `${d.key} (${whyLabel(str(d.why))})` : t("a deleted link"))).join(", ");
}

/** When something happens, relative to now ("in 3 days"), from an ISO date parameter. */
const when = (date: unknown, now: number): string => (str(date) ? fmtRelative(str(date), now) : "");

/** The title and body to show, in the UI language when the alert type is known. */
export function itemText(item: InboxItem, now = Date.now()): { title: string; body: string } {
  const p = item.params ?? {};
  const fallback = { title: item.title, body: item.body ?? "" };
  const router = str(p.router);
  switch (item.source) {
    case "router.dead_target":
      return { title: t("“{router}” points to a link that no longer works", { router }), body: t("{links}: the redirect skips these.", { links: deadLinks(p) }) };
    case "router.unreachable_rule":
      return { title: t("“{router}” has rules that never match", { router }), body: t("Rules {rules} come after a rule without a condition or have a broken condition.", { rules: str(p.rules) }) };
    case "router.split_over_100":
      return { title: t("“{router}”: traffic shares add up to {total}%", { router, total: num(p.total) }), body: t("Shares above 100% are cut off: the last rules of the split get less than set.") };
    case "router.loop":
      return { title: t("“{router}” sends visitors in a loop", { router }), body: t("Its rules lead back to it through other links; the redirect stops at the loop.") };
    case "usage.high":
    case "usage.full": {
      const meter = str(p.meter) as UsageField;
      const label = meterLabel(meter, { used: num(p.used), limit: num(p.limit), plan: num(p.limit), bonus: 0 });
      return item.source === "usage.full"
        ? { title: t("Limit reached: {meter}", { meter: label }), body: t("Creating more is refused until the plan grows.") }
        : { title: t("{pct}% used: {meter}", { pct: num(p.pct), meter: label }), body: t("You're getting close to your plan's limit.") };
    }
    case "link.click_limit_reached":
      return { title: t("Link {key} reached its click limit", { key: str(p.key) }), body: t("All {limit} clicks are used; visitors now see the link as unavailable.", { limit: num(p.limit) }) };
    case "links.expiring": {
      const count = num(p.count);
      const title = count === 1
        ? t("Link {key} expires {when}", { key: str(p.keys), when: when(p.date, now) })
        : t("{count} links expire within 7 days", { count });
      return { title, body: t("Extend them in the link's schedule if they should keep working.") };
    }
    case "preview.failing": {
      const count = num(p.count);
      const title = count === 1 ? t("The preview of {key} can't be refreshed", { key: str(p.keys) }) : t("{count} link previews can't be refreshed", { count });
      return { title, body: t("Their target pages couldn't be read; shared links may show an old preview.") };
    }
    case "api_token.expiring":
      return { title: t("API token “{name}” expires {when}", { name: str(p.name), when: when(p.date, now) }), body: t("Create a new token and switch your integration to it before then.") };
    case "billing.past_due":
      return {
        title: t("Payment failed: your subscription is past due"),
        body: p.retry
          ? t("The last payment failed; it is tried again on {date}. Update the payment method to keep your plan.", { date: fmtDate(str(p.retry)) })
          : t("The last payment failed. Update the payment method to keep your plan."),
      };
    case "billing.cancel_at_end":
      return { title: t("Your subscription ends {when}", { when: when(p.date, now) }), body: t("It was cancelled at the period end; the organization then moves to the Free plan. Resume it to keep your plan.") };
    case "billing.term_ending":
      return { title: t("Your fixed-term plan ends {when}", { when: when(p.date, now) }), body: t("The last paid period of the term is running. Choose how to continue on the Plan page.") };
    case "link.target_down": {
      const why = causeText(str(p.cause) as HealthCause, num(p.httpStatus) || undefined);
      const then = p.backup ? t("Visitors go to the backup URL meanwhile.") : p.unavailable ? t("Visitors see a “temporarily unavailable” page.") : t("Add a backup URL to keep visitors moving.");
      return { title: t("Link {key} is broken", { key: str(p.key) }), body: `${why}. ${then}` };
    }
    case "link.target_unverifiable":
      return { title: t("Link {key} can't be checked", { key: str(p.key) }), body: t("{host} refuses automated checks; open the link yourself to make sure it works.", { host: str(p.host) }) };
    case "health.bonus_slot":
      return { title: `🎁 ${t("You earned a monitored host")}`, body: t("A friend you invited started paying: choose a host to monitor, and get alerted when its links break.") };
    case "health.monitoring_stopped":
      return { title: t("Monitoring of {host} stopped", { host: str(p.host) }), body: t("It was monitored for free; keep it monitored with one of your slots.") };
    default:
      return requestInboxText(item) ?? fallback;
  }
}

/** A usage alert whose meter the current referral formula rewards: the item also offers 🎁 invite. */
export function offersInvite(item: InboxItem, rewardable: Set<string>): boolean {
  if (item.source !== "usage.high" && item.source !== "usage.full") return false;
  const meter = str(item.params?.meter);
  return meter !== "" && rewardable.has(fieldOf(meter));
}

/** Where clicking an item goes: its in-app link; an item of another organization first switches to it. */
export function itemTarget(item: InboxItem, activeOrg: string | null): { path: string; switchOrg: string | null } | null {
  const link = item.link ?? "";
  if (!link) return null;
  if (/^https:\/\//.test(link)) return { path: link, switchOrg: null };
  if (!link.startsWith("/") || link.startsWith("//")) return null;
  const switchOrg = item.orgId && activeOrg && item.orgId !== activeOrg ? item.orgId : null;
  return { path: link, switchOrg };
}

/** Counts unread, unresolved items (what the badge shows for a loaded list). */
export const unreadIn = (items: InboxItem[]): number => items.filter((i) => !i.read && !i.resolved).length;
