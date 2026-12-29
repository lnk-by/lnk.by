import { describe, expect, it } from "vitest";
import { claimSettled, clearReferral, pendingClaim, REFERRAL_KEY, REFERRAL_TTL_MS, rememberReferral, type KeyValueStore } from "./referral";

function memStore(): KeyValueStore & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => void data.set(k, v),
    removeItem: (k) => void data.delete(k),
  };
}

const DAY = 24 * 3600 * 1000;

describe("referral storage", () => {
  it("is empty at first", () => {
    expect(pendingClaim(0, memStore())).toBeNull();
  });

  it("keeps a referral link", () => {
    const s = memStore();
    rememberReferral({ ref: "abc" }, 1000, s);
    expect(pendingClaim(2000, s)).toEqual({ ref: "abc" });
  });

  it("lets an invitation beat a referral link, whichever came first", () => {
    const s = memStore();
    rememberReferral({ ref: "abc" }, 1000, s);
    rememberReferral({ invite: "tok" }, 2000, s);
    expect(pendingClaim(3000, s)).toEqual({ invite: "tok" });
    rememberReferral({ ref: "later" }, 4000, s);
    expect(pendingClaim(5000, s)).toEqual({ invite: "tok" });
    // both in one URL: the invitation
    const t = memStore();
    rememberReferral({ invite: "tok2", ref: "abc" }, 1000, t);
    expect(pendingClaim(1000, t)).toEqual({ invite: "tok2" });
  });

  it("replaces an older invitation with a newer one and a referral link with a newer one", () => {
    const s = memStore();
    rememberReferral({ invite: "one" }, 1000, s);
    rememberReferral({ invite: "two" }, 2000, s);
    expect(pendingClaim(2000, s)).toEqual({ invite: "two" });
    const t = memStore();
    rememberReferral({ ref: "a" }, 1000, t);
    rememberReferral({ ref: "b" }, 2000, t);
    expect(pendingClaim(2000, t)).toEqual({ ref: "b" });
  });

  it("ignores empty values", () => {
    const s = memStore();
    rememberReferral({ ref: "abc" }, 1000, s);
    rememberReferral({ invite: "  ", ref: null }, 2000, s);
    expect(pendingClaim(2000, s)).toEqual({ ref: "abc" });
  });

  it("forgets a referral after 30 days", () => {
    const s = memStore();
    rememberReferral({ ref: "abc" }, 0, s);
    expect(pendingClaim(29 * DAY, s)).toEqual({ ref: "abc" });
    expect(pendingClaim(REFERRAL_TTL_MS, s)).toBeNull();
    expect(s.data.has(REFERRAL_KEY)).toBe(false);
  });

  it("lets a referral link replace an expired invitation", () => {
    const s = memStore();
    rememberReferral({ invite: "old" }, 0, s);
    rememberReferral({ ref: "abc" }, 31 * DAY, s);
    expect(pendingClaim(31 * DAY, s)).toEqual({ ref: "abc" });
  });

  it("drops a corrupt value", () => {
    const s = memStore();
    s.setItem(REFERRAL_KEY, "{not json");
    expect(pendingClaim(0, s)).toBeNull();
    expect(s.data.has(REFERRAL_KEY)).toBe(false);
  });

  it("clears", () => {
    const s = memStore();
    rememberReferral({ ref: "abc" }, 0, s);
    clearReferral(s);
    expect(pendingClaim(0, s)).toBeNull();
  });

  it("settles on success and refusals, not on network, server errors or 403", () => {
    expect(claimSettled(200)).toBe(true);
    expect(claimSettled(400)).toBe(true);
    expect(claimSettled(404)).toBe(true);
    expect(claimSettled(409)).toBe(true);
    expect(claimSettled(403)).toBe(false);
    expect(claimSettled(0)).toBe(false);
    expect(claimSettled(undefined)).toBe(false);
    expect(claimSettled(500)).toBe(false);
    expect(claimSettled(503)).toBe(false);
  });
});
