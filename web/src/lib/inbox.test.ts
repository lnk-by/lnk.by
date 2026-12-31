import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "./i18n";
import type { InboxItem } from "../api/types";
import { alertTypeName, badgeText, itemTarget, itemText, offersInvite, severityIcon, severityLabel, unreadIn } from "./inbox";

beforeAll(async () => {
  await initI18n();
});

const item = (over: Partial<InboxItem> = {}): InboxItem => ({
  id: "1",
  orgId: "org-a",
  audience: "members",
  severity: "warning",
  title: "Stored title",
  body: "Stored body",
  link: "/plan",
  source: "something.new",
  read: false,
  resolved: false,
  createdAt: "2026-12-29T10:00:00Z",
  ...over,
});

describe("inbox helpers", () => {
  it("badges: nothing for zero, 99+ past 99", () => {
    expect(badgeText(0)).toBe("");
    expect(badgeText(7)).toBe("7");
    expect(badgeText(99)).toBe("99");
    expect(badgeText(250)).toBe("99+");
  });

  it("severity has an icon and a label, not just a colour", () => {
    expect(severityIcon("problem")).toBe("🛑");
    expect(severityIcon("warning")).toBe("⚠️");
    expect(severityIcon("info")).toBe("ℹ️");
    expect(severityLabel("problem")).toBe("Problem");
  });

  it("unknown sources fall back to the stored text; announcements too", () => {
    expect(itemText(item())).toEqual({ title: "Stored title", body: "Stored body" });
    expect(itemText(item({ source: "announcement", body: undefined }))).toEqual({ title: "Stored title", body: "" });
  });

  it("renders known alerts from their params", () => {
    const now = Date.parse("2026-12-29T10:00:00Z");
    expect(itemText(item({ source: "usage.full", params: { meter: "maxCampaigns", used: 1, limit: 1, pct: 100 } })).title).toBe("Limit reached: 1 of 1 campaigns");
    expect(itemText(item({ source: "usage.high", params: { meter: "maxShortURLs", used: 20, limit: 25, pct: 80 } })).title).toBe("80% used: 20 of 25 short links");
    // link health (docs/LINK_HEALTH.md)
    expect(itemText(item({ source: "link.target_down", params: { key: "sale", cause: "gone", httpStatus: 404, backup: "https://b.test/" } }))).toEqual({
      title: "Link sale is broken", body: "The page no longer exists (HTTP 404). Visitors go to the backup URL meanwhile.",
    });
    expect(itemText(item({ source: "link.target_down", params: { key: "sale", cause: "unreachable", unavailable: true } })).body).toBe("The site can't be reached. Visitors see a “temporarily unavailable” page.");
    expect(itemText(item({ source: "link.target_down", params: { key: "sale", cause: "failing" } })).body).toContain("Add a backup URL");
    expect(itemText(item({ source: "link.target_unverifiable", params: { key: "sale", host: "x.test" } })).title).toBe("Link sale can't be checked");
    expect(itemText(item({ source: "health.bonus_slot", params: {} })).title).toBe("🎁 You earned a monitored host");
    expect(itemText(item({ source: "health.monitoring_stopped", params: { host: "x.test" } })).title).toBe("Monitoring of x.test stopped");
    expect(["link.target_down", "link.target_unverifiable", "health.bonus_slot", "health.monitoring_stopped"].map(alertTypeName)).toEqual(["Broken links", "Links that can't be checked", "Monitored host earned", "Free monitoring stopped"]);
    expect(itemText(item({ source: "router.dead_target", params: { router: "Promo", dead: [{ key: "abc", why: "expired" }, { key: "", why: "deleted" }] } }))).toEqual({
      title: "“Promo” points to a link that no longer works",
      body: "abc (expired), a deleted link: the redirect skips these.",
    });
    expect(itemText(item({ source: "links.expiring", params: { count: 3, keys: "a, b, c" } })).title).toBe("3 links expire within 7 days");
    expect(itemText(item({ source: "links.expiring", params: { count: 1, keys: "a", date: "2027-01-01T10:00:00Z" } }), now).title).toBe("Link a expires in 3 days");
    expect(itemText(item({ source: "api_token.expiring", params: { name: "CI", date: "2026-12-30T10:00:00Z" } }), now).title).toBe("API token “CI” expires tomorrow");
    expect(itemText(item({ source: "billing.past_due", params: {} })).body).toBe("The last payment failed. Update the payment method to keep your plan.");
  });

  it("offers the referral invite only for usage alerts of a rewarded meter", () => {
    const rewardable = new Set(["maxShortURLs"]);
    expect(offersInvite(item({ source: "usage.full", params: { meter: "maxShortURLs" } }), rewardable)).toBe(true);
    expect(offersInvite(item({ source: "usage.high", params: { meter: "maxSeats" } }), rewardable)).toBe(false);
    expect(offersInvite(item({ source: "router.loop", params: { meter: "maxShortURLs" } }), rewardable)).toBe(false);
  });

  it("targets: in-app links, switching organization when the item belongs to another one", () => {
    expect(itemTarget(item(), "org-a")).toEqual({ path: "/plan", switchOrg: null });
    expect(itemTarget(item(), "org-b")).toEqual({ path: "/plan", switchOrg: "org-a" });
    expect(itemTarget(item({ orgId: undefined, link: "https://example.com/news" }), "org-b")).toEqual({ path: "https://example.com/news", switchOrg: null });
    expect(itemTarget(item({ link: "" }), "org-a")).toBeNull();
    expect(itemTarget(item({ link: "//evil.example" }), "org-a")).toBeNull();
    expect(itemTarget(item({ link: "javascript:alert(1)" }), "org-a")).toBeNull();
  });

  it("counts unread, unresolved items and names alert types", () => {
    expect(unreadIn([item(), item({ read: true }), item({ resolved: true })])).toBe(1);
    expect(alertTypeName("usage.full")).toBe("Usage limit reached");
    expect(alertTypeName("x.y")).toBe("x.y");
  });
});
