import { describe, expect, it } from "vitest";
import type { ReferralTerms } from "../api/types";
import { isFull, limitErrorField, lockedActions, meterActions, meterLabel, meterLevel, rewardHint, rewardableFields, rewardableNames, usedPct } from "./usage";

const terms = (over: Partial<ReferralTerms> = {}): ReferralTerms => ({
  enabled: true,
  maxReferrals: 10,
  holdDays: 30,
  rates: { USD: { maxShortURLs: 1000, maxLandingPages: 50, maxRouters: 5, storageMb: 500 } },
  maxCounted: { USD: 10000 },
  minPayment: { USD: 900 },
  milestones: { customKeys: 3, qrStats: 10 },
  resumeDays: 90,
  active: 0,
  waiting: 0,
  bonus: {},
  flags: [],
  ...over,
});

describe("meter state", () => {
  it("computes the share, the level and fullness", () => {
    expect(usedPct({ used: 2, limit: 5 })).toBe(40);
    expect(usedPct({ used: 7, limit: 5 })).toBe(100);
    expect(usedPct({ used: 3, limit: -1 })).toBeNull();
    expect(usedPct({ used: 0, limit: 0 })).toBe(100);
    expect(meterLevel({ used: 3, limit: 5 })).toBe("ok");
    expect(meterLevel({ used: 4, limit: 5 })).toBe("warn");
    expect(meterLevel({ used: 5, limit: 5 })).toBe("full");
    expect(meterLevel({ used: 9, limit: -1 })).toBe("ok");
    expect(isFull({ used: 0, limit: 0 })).toBe(true);
  });

  it("labels the meter", () => {
    expect(meterLabel("maxCampaigns", { used: 2, plan: 5, bonus: 0, limit: 5 })).toBe("2 of 5 campaigns");
    expect(meterLabel("maxShortURLs", { used: 3, plan: -1, bonus: 0, limit: -1 })).toBe("3 short links · unlimited");
    expect(meterLabel("storageMb", { used: 4, usedBytes: 3 * 1024 * 1024, plan: 100, bonus: 0, limit: 100 })).toBe("3 MB of 100 MB storage");
    expect(meterLabel("maxApiTokens", { used: 0, plan: 0, bonus: 0, limit: 0 })).toBe("API tokens: not on your plan");
  });
});

describe("rewardable features (the honesty rule)", () => {
  it("lists what the current formula rewards, nothing while the program is off", () => {
    const r = rewardableFields(terms());
    expect([...r].sort()).toEqual(["customKeys", "maxLandingPages", "maxRouters", "maxShortURLs", "qrStats", "storageMb"]);
    expect(rewardableFields(terms({ enabled: false })).size).toBe(0);
    expect(rewardableFields(null).size).toBe(0);
    // a zero rate or a 0 (off) milestone rewards nothing
    expect(rewardableFields(terms({ rates: { USD: { maxCampaigns: 0 } }, milestones: { customQR: 0 } })).size).toBe(0);
    // any currency counts
    expect(rewardableFields(terms({ rates: { ILS: { max_campaigns: 10 } }, milestones: {} })).has("maxCampaigns")).toBe(true);
  });

  it("names the rewardable ones among some fields", () => {
    expect(rewardableNames(terms(), ["maxShortURLs", "maxSeats", "maxRouters", "maxShortURLs"])).toEqual(["Short links", "Routers"]);
  });

  it("hints how a friend raises a feature, from the real numbers", () => {
    expect(rewardHint(terms(), "maxShortURLs")).toBe("+10 for each $1 a friend pays a month");
    expect(rewardHint(terms(), "maxRouters")).toBe("+1 for every $20 a friend pays a month");
    expect(rewardHint(terms(), "storageMb")).toBe("+5 MB for each $1 a friend pays a month");
    expect(rewardHint(terms(), "customKeys")).toBe("free with 3 paying friends");
    expect(rewardHint(terms(), "maxSeats")).toBeNull();
    expect(rewardHint(terms({ enabled: false }), "maxShortURLs")).toBeNull();
  });
});

describe("meterActions", () => {
  const r = rewardableFields(terms());
  const base = { field: "maxShortURLs", thresholdPct: 0, isAdmin: true, rewardable: r };

  it("threshold 0 = always show the buttons", () => {
    expect(meterActions({ ...base, meter: { used: 0, limit: 25 } })).toEqual({ show: true, upgrade: true, invite: true, askAdmin: false });
  });

  it("below the threshold shows nothing; at it and when full it shows the buttons", () => {
    expect(meterActions({ ...base, thresholdPct: 80, meter: { used: 19, limit: 25 } }).show).toBe(false);
    expect(meterActions({ ...base, thresholdPct: 80, meter: { used: 20, limit: 25 } }).show).toBe(true);
    // full always shows them, even with a 100 % threshold
    expect(meterActions({ ...base, thresholdPct: 100, meter: { used: 25, limit: 25 } }).upgrade).toBe(true);
    expect(meterActions({ ...base, thresholdPct: 100, meter: { used: 24, limit: 25 } }).show).toBe(false);
  });

  it("unlimited never nudges", () => {
    expect(meterActions({ ...base, meter: { used: 999, limit: -1 } }).show).toBe(false);
  });

  it("a plain member is told to ask an admin, never shown the buttons", () => {
    expect(meterActions({ ...base, isAdmin: false, meter: { used: 25, limit: 25 } })).toEqual({ show: true, upgrade: false, invite: false, askAdmin: true });
  });

  it("invites only for a rewarded feature", () => {
    expect(meterActions({ ...base, field: "maxSeats", meter: { used: 2, limit: 2 } })).toEqual({ show: true, upgrade: true, invite: false, askAdmin: false });
    expect(meterActions({ ...base, field: "maxCampaigns", meter: { used: 1, limit: 1 } }).invite).toBe(false);
    expect(meterActions({ ...base, rewardable: rewardableFields(terms({ enabled: false })), meter: { used: 1, limit: 1 } }).invite).toBe(false);
  });

  it("locked features: Upgrade, plus Invite when a milestone grants it", () => {
    expect(lockedActions("customKeys", true, r)).toEqual({ show: true, upgrade: true, invite: true, askAdmin: false });
    expect(lockedActions("statsLevel", true, r).invite).toBe(false);
    expect(lockedActions(null, true, r).invite).toBe(false);
    expect(lockedActions("customKeys", false, r).askAdmin).toBe(true);
  });
});

describe("limitErrorField", () => {
  it("maps the API's limit messages to the feature", () => {
    expect(limitErrorField("forbidden: campaign quota of 1 reached for plan 0")).toBe("maxCampaigns");
    expect(limitErrorField("forbidden: per-campaign quota of 5 reached for plan 0")).toBe("maxUrlsPerCampaign");
    expect(limitErrorField("short-URL quota of 25 reached for plan 0")).toBe("maxShortURLs");
    expect(limitErrorField("landing-page quota of 3 reached for plan 0")).toBe("maxLandingPages");
    expect(limitErrorField("seat limit of 2 reached for plan 0 (members + pending invites)")).toBe("maxSeats");
    expect(limitErrorField("a custom short code is not available on plan 0")).toBe("customKeys");
    expect(limitErrorField("password-protected links are not available on plan 0")).toBe("linkPasswords");
    expect(limitErrorField("storage full: 99 MB of 100 MB used")).toBe("storageMb");
    expect(limitErrorField("API tokens are not included in plan Free")).toBe("maxApiTokens");
    expect(limitErrorField("not found")).toBeNull();
    expect(limitErrorField(null)).toBeNull();
  });
});
