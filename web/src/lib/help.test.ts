import { describe, expect, it } from "vitest";
import { allTopics, helpFor, topicIdFor } from "./help";

describe("help content", () => {
  it("maps every main screen to its topic", () => {
    const cases: [string, string | null][] = [
      ["/", "links"],
      ["/?q=x", "links"],
      ["/analytics", "analytics"],
      ["/analytics/abc12", "analytics-detail"],
      ["/analytics/flows", "flows"],
      ["/analytics/flows/router/1", "flows"],
      ["/pages", "pages"],
      ["/pages/123", "pages"],
      ["/campaigns", "campaigns"],
      ["/campaigns/9", "campaigns"],
      ["/organizations", "organizations"],
      ["/plan", "plan"],
      ["/plan/compose", "plan-compose"],
      ["/referrals", "referrals"],
      ["/api-tokens", "api-tokens"],
      ["/settings/notifications", "notifications"],
      ["/settings", "settings"],
      ["/audit", "audit"],
      ["/protections", "protections"],
      ["/admin/settings", "admin"],
      ["/login", null],
      ["/join", null],
    ];
    for (const [path, id] of cases) expect(topicIdFor(path), path).toBe(id);
    expect(helpFor("/nowhere")).toBeNull();
  });

  it("gives each topic a purpose, 2–6 how-tos and in-app related links", () => {
    const ids = new Set<string>();
    for (const tp of allTopics()) {
      expect(ids.has(tp.id), tp.id).toBe(false);
      ids.add(tp.id);
      expect(tp.title).not.toBe("");
      expect(tp.purpose).not.toBe("");
      expect(tp.howtos.length, tp.id).toBeGreaterThanOrEqual(2);
      expect(tp.howtos.length, tp.id).toBeLessThanOrEqual(6);
      for (const l of tp.related) {
        expect(l.to.startsWith("/"), l.to).toBe(true);
        expect(l.label).not.toBe(l.to);
        expect(topicIdFor(l.to), l.to).not.toBeNull();
      }
    }
  });

  it("offers the guided tours on their screens", () => {
    expect(helpFor("/")?.tour).toBe("links");
    expect(helpFor("/analytics")?.tour).toBe("analytics");
    expect(helpFor("/analytics/flows")?.tour).toBe("router");
  });
});
