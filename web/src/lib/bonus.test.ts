import { describe, expect, it } from "vitest";
import { bonusSummary, deltaList, fieldOf, flagFromBonus, hasBonus, limitParts, limitText } from "./bonus";

describe("bonus on limits", () => {
  const ent = { maxShortURLs: 1300, maxCampaigns: -1, maxLandingPages: 5, bonus: { maxShortURLs: 300, maxCampaigns: 10 }, bonusFlags: ["customKeys"] };

  it("splits an effective limit into the plan's part and the bonus", () => {
    expect(limitParts(ent, "maxShortURLs")).toEqual({ value: 1300, base: 1000, bonus: 300, unlimited: false });
    expect(limitParts(ent, "maxLandingPages")).toEqual({ value: 5, base: 5, bonus: 0, unlimited: false });
  });

  it("leaves unlimited alone", () => {
    expect(limitParts(ent, "maxCampaigns")).toEqual({ value: -1, base: -1, bonus: 0, unlimited: true });
    expect(limitText(ent, "maxCampaigns")).toBe("unlimited");
  });

  it("never shows a bonus above the value", () => {
    expect(limitParts({ maxRouters: 2, bonus: { maxRouters: 5 } }, "maxRouters")).toEqual({ value: 2, base: 0, bonus: 2, unlimited: false });
  });

  it("formats base + bonus", () => {
    expect(limitText(ent, "maxShortURLs")).toBe("1,000 + 300 bonus");
    expect(limitText(ent, "maxLandingPages")).toBe("5");
    expect(limitText({ maxShortURLs: 25 }, "maxShortURLs")).toBe("25");
  });

  it("knows flags and whether there is any bonus", () => {
    expect(flagFromBonus(ent, "customKeys")).toBe(true);
    expect(flagFromBonus(ent, "qrStats")).toBe(false);
    expect(hasBonus(ent)).toBe(true);
    expect(hasBonus({ bonus: {}, bonusFlags: [] })).toBe(false);
    expect(hasBonus({})).toBe(false);
    expect(hasBonus(null)).toBe(false);
  });

  it("maps columns to field names", () => {
    expect(fieldOf("max_short_urls")).toBe("maxShortURLs");
    expect(fieldOf("custom_keys")).toBe("customKeys");
    expect(fieldOf("maxShortURLs")).toBe("maxShortURLs");
  });

  it("lists deltas in a stable order, skipping zeros", () => {
    // English plural forms aren't loaded in tests, so the catalog key's form is used
    expect(deltaList({ max_campaigns: 1, max_short_urls: 300, max_routers: 0 })).toBe("+300 short links, +1 campaigns");
    expect(deltaList(null)).toBe("");
    expect(bonusSummary(ent)).toBe("+300 short links, +10 campaigns, Custom short codes");
  });
});
