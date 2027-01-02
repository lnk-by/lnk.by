import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "./i18n";
import type { ReferralTerms } from "../api/types";
import { isFull, limitErrorField, lockedActions, meterActions, meterLabel, meterLevel, nextStepText, rewardHint, rewardLine, rewardableFields, rewardableNames, usedPct } from "./usage";
import { stepSentences } from "./referralText";

const terms = (over: Partial<ReferralTerms> = {}): ReferralTerms => ({
  enabled: true,
  maxReferrals: 10,
  holdDays: 30,
  rates: { USD: { maxShortURLs: 1000, maxLandingPages: 50, maxRouters: 5, storageMb: 500 } },
  maxCounted: { USD: 10000 },
  minPayment: { USD: 900 },
  milestones: { customKeys: 3, qrStats: 10, linkPasswords: 1 },
  perReferrals: { maxApiTokens: 3, maxSeats: 1 },
  stepBonus: { every: 10, percent: 25, maxSteps: 0 },
  resumeDays: 90,
  active: 0,
  waiting: 0,
  bonus: {},
  flags: [],
  ...over,
});

// the English plural forms ("1 router", "1 API token") live in the catalog
beforeAll(async () => {
  await initI18n();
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
    expect([...r].sort()).toEqual(["customKeys", "linkPasswords", "maxApiTokens", "maxLandingPages", "maxRouters", "maxSeats", "maxShortURLs", "qrStats", "storageMb"]);
    expect(rewardableFields(terms({ enabled: false })).size).toBe(0);
    expect(rewardableFields(null).size).toBe(0);
    // a zero rate or a 0 (off) milestone rewards nothing
    expect(rewardableFields(terms({ rates: { USD: { maxCampaigns: 0 } }, milestones: { customQR: 0 }, perReferrals: { maxSeats: 0 } })).size).toBe(0);
    // any currency counts
    expect(rewardableFields(terms({ rates: { ILS: { max_campaigns: 10 } }, milestones: {} })).has("maxCampaigns")).toBe(true);
  });

  it("names the rewardable ones among some fields", () => {
    expect(rewardableNames(terms(), ["maxShortURLs", "maxCampaigns", "maxRouters", "maxShortURLs"])).toEqual(["Short links", "Routers"]);
  });

  it("hints how a friend raises a feature, from the real numbers", () => {
    expect(rewardHint(terms(), "maxShortURLs")).toBe("+10 for each $1 a friend pays a month");
    expect(rewardHint(terms(), "maxRouters")).toBe("+1 for every $20 a friend pays a month");
    expect(rewardHint(terms(), "storageMb")).toBe("+5 MB for each $1 a friend pays a month");
    expect(rewardHint(terms(), "customKeys")).toBe("free with 3 paying friends");
    expect(rewardHint(terms(), "maxApiTokens")).toBe("+1 for every 3 paying friends");
    expect(rewardHint(terms(), "maxSeats")).toBe("+1 for each paying friend");
    expect(rewardHint(terms(), "maxCampaigns")).toBeNull();
    expect(rewardHint(terms({ enabled: false }), "maxShortURLs")).toBeNull();
  });

  it("the always-visible line names the feature", () => {
    expect(rewardLine(terms(), "maxShortURLs")).toBe("+10 short links per $1 your friends pay a month");
    expect(rewardLine(terms(), "maxRouters")).toBe("+1 router for every $20 your friends pay a month");
    expect(rewardLine(terms(), "storageMb")).toBe("+5 MB of storage per $1 your friends pay a month");
    expect(rewardLine(terms(), "maxApiTokens")).toBe("+1 API token for every 3 paying friends");
    expect(rewardLine(terms(), "maxSeats")).toBe("+1 member for each paying friend");
    expect(rewardLine(terms(), "linkPasswords")).toBe("Password-protected links with 1 paying friend");
    expect(rewardLine(terms(), "customKeys")).toBe("Custom short codes with 3 paying friends");
    expect(rewardLine(terms(), "maxCampaigns")).toBeNull();
    expect(rewardLine(terms(), "statsLevel")).toBeNull();
    expect(rewardLine(terms({ enabled: false }), "maxShortURLs")).toBeNull();
  });

  it("the step bonus: what's next, and the terms", () => {
    expect(nextStepText(terms({ active: 7 }))).toBe("3 more paying friends to +25% on your whole bonus");
    expect(nextStepText(terms({ active: 0 }))).toBe("10 more paying friends to +25% on your whole bonus");
    expect(nextStepText(terms({ active: 10 })), "the next step needs more friends than the cap").toBeNull();
    expect(nextStepText(terms({ active: 12, maxReferrals: 30 }))).toBe("8 more paying friends to +50% on your whole bonus");
    expect(nextStepText(terms({ active: 12, maxReferrals: 30, stepBonus: { every: 10, percent: 25, maxSteps: 1 } }))).toBeNull();
    expect(nextStepText(terms({ stepBonus: { every: 0, percent: 25, maxSteps: 0 } }))).toBeNull();
    expect(stepSentences(terms())).toEqual([
      "+1 member for each paying friend.",
      "+1 API token for every 3 paying friends.",
      "Every 10 paying friends: +25% on your whole bonus, on the house (on the capacity their payments earn).",
    ]);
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

  it("invites at 0 used (threshold 0), also for a per-friends step", () => {
    expect(meterActions({ ...base, field: "maxApiTokens", meter: { used: 0, limit: 0 } }).invite).toBe(true);
    expect(meterActions({ ...base, field: "maxSeats", meter: { used: 0, limit: 2 } }).invite).toBe(true);
  });

  it("invites only for a rewarded feature", () => {
    expect(meterActions({ ...base, field: "maxBrandProtections", meter: { used: 2, limit: 2 } })).toEqual({ show: true, upgrade: true, invite: false, askAdmin: false });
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
    expect(limitErrorField("forbidden: monitored host quota of 3 reached for plan 1")).toBe("maxMonitoredHosts");
    expect(limitErrorField("forbidden: link monitoring is not available on plan 0")).toBe("maxMonitoredHosts");
    expect(limitErrorField("seat limit of 2 reached for plan 0 (members + pending invites)")).toBe("maxSeats");
    expect(limitErrorField("a custom short code is not available on plan 0")).toBe("customKeys");
    expect(limitErrorField("password-protected links are not available on plan 0")).toBe("linkPasswords");
    expect(limitErrorField("storage full: 99 MB of 100 MB used")).toBe("storageMb");
    expect(limitErrorField("API tokens are not included in plan Free")).toBe("maxApiTokens");
    expect(limitErrorField("conditional/transparent routing is not available on plan 0")).toBe("smartRouting");
    expect(limitErrorField("choosing a QR code's ref is not included in your plan")).toBe("customQRRefs");
    expect(limitErrorField("a branded QR (logo) is not available on plan 0")).toBe("customQR");
    expect(limitErrorField("not found")).toBeNull();
    expect(limitErrorField(null)).toBeNull();
  });
});
