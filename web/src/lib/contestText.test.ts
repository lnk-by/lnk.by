import { describe, expect, it } from "vitest";
import type { ContestPeriodStanding, ContestPrize, ContestRules } from "../api/types";
import { daysLeft, fmtMultiplier, periodLabel, placesText, prizeLine, publicEntryName, rankLine, rulesSentences } from "./contestText";

const standing = (over: Partial<ContestPeriodStanding> = {}): ContestPeriodStanding => ({
  period: "month",
  startsAt: "2026-12-01T00:00:00Z",
  endsAt: "2027-01-01T00:00:00Z",
  minQualified: 3,
  winners: 1,
  overall: { rank: 3, entries: 12, qualified: 5, gap: { toNext: 2, nextRank: 2, toQualify: 0 } },
  country: { country: "IL", rank: 1, entries: 2, qualified: 5, gap: { toNext: 0, nextRank: 0, toQualify: 0 } },
  ...over,
});

describe("contest text", () => {
  it("formats multipliers and periods", () => {
    expect(fmtMultiplier(2)).toBe("2×");
    expect(fmtMultiplier(1.25)).toBe("1.25×");
    expect(periodLabel("month", "2026-12-01T00:00:00Z")).toBe("December 2026");
    expect(periodLabel("year", "2026-01-01T00:00:00Z")).toBe("2026");
  });

  it("builds the own-rank line with the country and the gap", () => {
    expect(rankLine(standing())).toBe("You're #3 this month (5 paying friends) · #1 in Israel · 2 more to reach #2");
    expect(rankLine(standing({ period: "year" }))).toBe("You're #3 this year (5 paying friends) · #1 in Israel · 2 more to reach #2");
  });

  it("asks for the minimum first, and handles no friends yet", () => {
    const below = standing({ overall: { rank: 1, entries: 1, qualified: 1, gap: { toNext: 0, nextRank: 0, toQualify: 2 } }, country: null });
    expect(rankLine(below)).toBe("You're #1 this month (1 paying friends) · 2 more to qualify");
    const none = standing({ overall: { rank: 0, entries: 4, qualified: 0, gap: { toNext: 3, nextRank: 4, toQualify: 3 } }, country: null });
    expect(rankLine(none)).toBe("No paying friends confirmed this month yet · 3 more to qualify");
  });

  it("works with the country scope only", () => {
    expect(rankLine(standing({ overall: null }))).toBe("You're #1 in Israel this month (5 paying friends)");
  });

  it("names public entries only with consent", () => {
    expect(publicEntryName({ name: "Acme", country: "IL" })).toBe("Acme");
    expect(publicEntryName({ name: "", country: "IL" })).toBe("an organization from Israel");
    expect(publicEntryName({ name: "", country: "" })).toBe("an organization");
  });

  it("describes prizes", () => {
    const p: ContestPrize = {
      contestId: "k", period: "month", startsAt: "2026-12-01T00:00:00Z", scope: "overall", rank: 1, qualified: 5, multiplier: 2,
      status: "active", from: "2027-01-01T00:00:00Z", until: "2027-02-01T00:00:00Z",
    };
    expect(prizeLine(p)).toBe("You won December 2026 overall (#1): 2× your Referral bonus until 1/31/2027");
    expect(prizeLine({ ...p, status: "pending", scope: "country", country: "IL" })).toBe("You won December 2026 in Israel (#1): 2× your Referral bonus, starting after review");
    expect(prizeLine({ ...p, status: "ended" })).toBe("December 2026 overall (#1): 2×, ended");
  });

  it("counts days left", () => {
    expect(daysLeft("2027-01-01T00:00:00Z", Date.parse("2026-12-29T12:00:00Z"))).toBe(2);
    expect(daysLeft("2027-01-01T00:00:00Z", Date.parse("2027-01-02T00:00:00Z"))).toBe(0);
  });

  it("generates the rules from the config", () => {
    expect(placesText([2, 1.5, 1.25], 3)).toBe("#1 — 2×, #2 — 1.5×, #3 — 1.25×");
    expect(placesText([2], 2)).toBe("#1 — 2×, #2 — 2×");
    const r: ContestRules = {
      enabled: true, holdDays: 30, autoApprove: false, revocationDays: 60, reawardOnRevocation: true, maxMultiplier: 8, scopes: ["overall", "country"],
      excludedCountries: ["IT"], startsAt: "2027-01-01T00:00:00Z",
      periods: [
        { period: "month", winners: 3, multipliers: [2, 1.5, 1.25], minQualified: 3 },
        { period: "year", winners: 1, multipliers: [4], minQualified: 10 },
      ],
    };
    const text = rulesSentences(r).join("\n");
    expect(text).toContain("A friend counts in the month their first 30 paid days complete.");
    expect(text).toContain("Monthly contest (calendar month): the top 3 organizations with at least 3 paying friends win #1 — 2×, #2 — 1.5×, #3 — 1.25×.");
    expect(text).toContain("Yearly contest (calendar year)");
    expect(text).toContain("up to 8× in total");
    expect(text).toContain("our team reviews them");
    expect(text).toContain("Italy");
    expect(text).toContain("overall and in their country");
    expect(text).not.toContain("@");
    expect(text).toContain("the prize may move to the next organization");
    const only = rulesSentences({ ...r, scopes: ["overall"], excludedCountries: [], autoApprove: true, startsAt: null }).join("\n");
    expect(only).toContain("Organizations compete overall.");
    expect(only).not.toContain("first contest starts");
    expect(only).not.toContain("reviews them");
    const vacant = rulesSentences({ ...r, reawardOnRevocation: false }).join("\n");
    expect(vacant).toContain("the place stays vacant");
    expect(vacant).not.toContain("move to the next organization");
  });
});

describe("contest editor helpers", () => {
  it("parses multipliers and countries", async () => {
    const { parseMultipliers, parseCountries, multipliersText, defaultContests } = await import("./contestText");
    expect(parseMultipliers("2, 1.5 1.25×")).toEqual([2, 1.5, 1.25]);
    expect(parseMultipliers("x, 0, -1")).toEqual([]);
    expect(multipliersText([2, 1.5])).toBe("2, 1.5");
    expect(parseCountries("it, FR;fr xyz")).toEqual(["IT", "FR"]);
    expect(defaultContests().enabled).toBe(false);
    expect(defaultContests().reawardOnRevocation).toBe(true);
  });

  it("previews the rules of an unsaved config and spots rules changes", async () => {
    const { defaultContests, rulesFromConfig, rulesChanged } = await import("./contestText");
    const c = { ...defaultContests(), enabled: true, periods: { month: { winners: 2, multipliers: [2, 1.5, 1.25], minQualified: 0 }, year: { winners: 0, multipliers: [4], minQualified: 10 } } };
    const r = rulesFromConfig(c, 30);
    expect(r.periods).toEqual([{ period: "month", winners: 2, multipliers: [2, 1.5], minQualified: 1 }]);
    expect(r.reawardOnRevocation).toBe(true);
    expect(rulesFromConfig({ ...c, reawardOnRevocation: false }, 30).reawardOnRevocation).toBe(false);
    expect(rulesChanged(c, { ...c })).toBe(false);
    expect(rulesChanged(c, { ...c, enabled: false, confirmRulesReviewed: true })).toBe(false); // the switch isn't a rule
    expect(rulesChanged(c, { ...c, scopes: ["country", "overall"] })).toBe(false); // same scopes, other order
    expect(rulesChanged(c, { ...c, scopes: ["overall"] })).toBe(true);
    expect(rulesChanged(c, { ...c, reawardOnRevocation: false })).toBe(true);
    expect(rulesChanged(undefined, defaultContests())).toBe(false);
  });
});
