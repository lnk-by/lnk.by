import { beforeAll, describe, expect, it } from "vitest";
import type { ReferralTerms } from "../api/types";
import { initI18n } from "./i18n";
import {
  notEligibleReason, oneUnit, perUnit, ratesSentence, REFERRAL_STATUSES, referralStatusName, referralStatusPill, referralStatusText,
  resyncConfirm, resyncResultText, standingText, termsSentences,
} from "./referralText";

beforeAll(() => initI18n());

const terms = (over: Partial<ReferralTerms> = {}): ReferralTerms => ({
  enabled: true,
  maxReferrals: 10,
  holdDays: 30,
  rates: { USD: { maxShortURLs: 1000, maxLandingPages: 50, storageMb: 0 } },
  maxCounted: { USD: 10000 },
  minPayment: { USD: 900 },
  milestones: { qrStats: 10, customKeys: 3, linkPasswords: 0 },
  perReferrals: {},
  stepBonus: { every: 0, percent: 0, maxSteps: 0 },
  resumeDays: 90,
  active: 3,
  waiting: 0,
  bonus: {},
  flags: [],
  ...over,
});

describe("referral statuses", () => {
  it("explains why a referral does not qualify", () => {
    expect(notEligibleReason("self")).toBe("that's you");
    expect(notEligibleReason("something_new")).toBe("something_new");
    expect(notEligibleReason(null)).toBe("");
  });

  it("writes the chip text for each status", () => {
    const r = (status: string, extra: object = {}) => referralStatusText({ status, reason: null, holdUntil: null, bonus: null, ...extra } as never);
    expect(r("invited")).toBe("Invited");
    expect(r("signed_up")).toBe("Signed up");
    expect(r("signed_up", { reason: "below_minimum" })).toBe("Signed up · Paying less than the minimum");
    expect(r("signed_up", { reason: "currency" })).toBe("Signed up · Doesn't qualify in this currency");
    expect(r("on_hold")).toBe("Paying — bonus soon");
    expect(r("on_hold", { holdUntil: "2027-01-15T00:00:00Z" })).toMatch(/^Paying — bonus on .*2027/);
    expect(r("active")).toBe("Active");
    expect(r("active", { bonus: { maxShortURLs: 100 } })).toBe("Active: +100 short links");
    expect(r("not_eligible", { reason: "disposable" })).toBe("Doesn't qualify — disposable email");
    expect(r("not_eligible")).toBe("Doesn't qualify");
    expect(r("mystery")).toBe("mystery");
    for (const s of ["waiting", "suspended", "ended", "revoked", "expired", "canceled"]) expect(r(s)).not.toBe(s);
  });

  it("names every status and colours the chips", () => {
    for (const s of REFERRAL_STATUSES) expect(referralStatusName(s)).not.toBe("");
    expect(referralStatusName("bogus" as never)).toBe("bogus");
    expect(referralStatusPill("active")).toBe("pill-approved");
    expect(referralStatusPill("waiting")).toBe("pill-pending");
    expect(referralStatusPill("revoked")).toBe("pill-rejected");
    expect(referralStatusPill("ended")).toBe("");
  });
});

describe("referral terms", () => {
  it("shows rates per one major unit", () => {
    expect(perUnit(1000)).toBe(10);
    expect(perUnit(33.4)).toBe(0.33);
    expect(oneUnit("USD")).toBe("$1");
    expect(ratesSentence("USD", { maxShortURLs: 1000, maxLandingPages: 50, storageMb: 0 })).toBe("10 short links, 0.5 landing pages per $1 a month");
  });

  it("writes the terms: rates with caps, friends, hold, milestones in order, steps", () => {
    const s = termsSentences(terms({ perReferrals: { maxApiTokens: 3, maxSeats: 1 }, stepBonus: { every: 5, percent: 10, maxSteps: 3 } }));
    expect(s[0]).toMatch(/^Each friend who subscribes/);
    expect(s[1]).toBe("• 10 short links, 0.5 landing pages per $1 a month · counted up to $100 a month · from $9 a month");
    expect(s).toContain("Up to 10 friends at once.");
    expect(s).toContain("The bonus starts 30 days after their first payment and lasts while they pay.");
    const ms = s.filter((x) => x.startsWith("With "));
    expect(ms).toEqual(["With 3 active friends: Custom short codes.", "With 10 active friends: QR statistics."]);
    expect(s.some((x) => /^\+1 .* for each paying friend\.$/.test(x))).toBe(true);
    expect(s.some((x) => x.includes("for every 3 paying friends."))).toBe(true);
    expect(s[s.length - 1]).toMatch(/^Every 5 paying friends: \+10%.* Up to \+30%\.$/);
  });

  it("leaves out the rate block without rates and the cap without maxSteps", () => {
    const s = termsSentences(terms({ rates: {}, milestones: {}, stepBonus: { every: 2, percent: 5, maxSteps: 0 } }));
    expect(s[0]).toBe("Up to 10 friends at once.");
    expect(s[s.length - 1]).not.toMatch(/Up to \+/);
  });

  it("summarizes the standing", () => {
    expect(standingText(terms())).toBe("Slots used: 3 of 10");
    expect(standingText(terms({ bonus: { maxShortURLs: 300 }, flags: ["customKeys"], boostPercent: 10 })))
      .toBe("Slots used: 3 of 10 · +300 short links · Custom short codes · step bonus +10% included");
  });

  it("reports a re-sync", () => {
    expect(resyncResultText({ organizations: 12, changed: 3, failed: 0 } as never)).toBe("Re-synced 12 organizations, 3 changed.");
    expect(resyncResultText({ organizations: 12, changed: 3, failed: 2 } as never)).toMatch(/ 2 failed — see the server log\.$/);
    expect(resyncConfirm().confirmLabel).toBe("Re-sync");
  });
});
