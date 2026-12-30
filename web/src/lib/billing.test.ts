import { describe, expect, it } from "vitest";
import { minorToInput, noBillingFilters, parseMinorAmount, paymentKindLabel, paymentStatusLabel, refundState, refundStateLabel, subscriptionStatusLabel, termEnd, termText, toQuery } from "./billing";

describe("billing manager filters", () => {
  it("drops empty filters", () => {
    expect(toQuery(noBillingFilters)).toEqual({
      query: {
        from: undefined, to: undefined, org: undefined, user: undefined, status: undefined, kind: undefined,
        provider: undefined, currency: undefined, plan: undefined, minAmount: undefined, maxAmount: undefined,
      },
      badAmount: false,
    });
  });

  it("sends amounts in minor units of the chosen currency", () => {
    const { query, badAmount } = toQuery({ ...noBillingFilters, min: "9.90", max: "100", currency: "usd", org: " Acme " });
    expect(badAmount).toBe(false);
    expect(query.minAmount).toBe("990");
    expect(query.maxAmount).toBe("10000");
    expect(query.currency).toBe("USD");
    expect(query.org).toBe("Acme");
  });

  it("uses whole units for zero-decimal currencies and two decimals without a currency", () => {
    expect(toQuery({ ...noBillingFilters, min: "1200", currency: "JPY" }).query.minAmount).toBe("1200");
    expect(toQuery({ ...noBillingFilters, min: "5" }).query.minAmount).toBe("500");
  });

  it("reports an amount that isn't one", () => {
    expect(toQuery({ ...noBillingFilters, max: "ten" }).badAmount).toBe(true);
    expect(toQuery({ ...noBillingFilters, min: "1.234", currency: "USD" }).badAmount).toBe(true);
  });
});

describe("refund amounts", () => {
  it("parses major units with the currency's decimals", () => {
    expect(parseMinorAmount("12.5", 2)).toBe(1250);
    expect(parseMinorAmount("12,50", 2)).toBe(1250);
    expect(parseMinorAmount("0.01", 2)).toBe(1);
    expect(parseMinorAmount("1200", 0)).toBe(1200);
    expect(parseMinorAmount("1.234", 3)).toBe(1234);
    expect(parseMinorAmount("1.234", 2)).toBeNull();
    expect(parseMinorAmount("1.5", 0)).toBeNull();
    expect(parseMinorAmount("-1", 2)).toBeNull();
    expect(parseMinorAmount("abc", 2)).toBeNull();
    expect(parseMinorAmount("", 2)).toBeNull();
  });

  it("formats minor units for the amount field", () => {
    expect(minorToInput(1250, 2)).toBe("12.50");
    expect(minorToInput(5, 2)).toBe("0.05");
    expect(minorToInput(1200, 0)).toBe("1200");
    expect(minorToInput(1234, 3)).toBe("1.234");
  });

  it("tells full and partial refunds apart", () => {
    expect(refundState({ kind: "initial", amountMinor: 900, refundedMinor: 0 })).toBeNull();
    expect(refundState({ kind: "initial", amountMinor: 900 })).toBeNull();
    expect(refundState({ kind: "renewal", amountMinor: 900, refundedMinor: 300 })).toBe("partial");
    expect(refundState({ kind: "renewal", amountMinor: 900, refundedMinor: 900 })).toBe("full");
    expect(refundState({ kind: "refund", amountMinor: -900, refundedMinor: 0 })).toBeNull();
  });
});

describe("fixed-term subscriptions", () => {
  const base = { periodsBilled: 3, termPeriods: 12, termEndsAt: "2027-03-01T10:00:00Z", termThenPlanName: null };

  it("describes a term, or nothing without one", () => {
    expect(termText({ ...base, termPeriods: null, termEndsAt: null })).toBeNull();
    const s = termText(base)!;
    expect(s).toContain("Payment 3 of 12");
    expect(s).toContain("then Free");
    expect(termText({ ...base, termThenPlanName: "Alumni" })).toContain("then Alumni");
  });

  it("computes the end like the server's renewals", () => {
    expect(termEnd("2026-04-01T10:00:00Z", "month", 1, 3)?.toISOString()).toBe("2026-06-01T10:00:00.000Z");
    expect(termEnd("2026-04-01T10:00:00Z", "month", 3, 3)?.toISOString()).toBe("2026-04-01T10:00:00.000Z");
    expect(termEnd("2026-04-01T10:00:00Z", "year", 1, 2)?.toISOString()).toBe("2027-04-01T10:00:00.000Z");
    expect(termEnd("2026-01-31T00:00:00Z", "month", 1, 2)?.toISOString()).toBe("2026-03-03T00:00:00.000Z"); // like Go's AddDate
    expect(termEnd("2026-04-01T10:00:00Z", "month", 4, 3)).toBeNull();
    expect(termEnd("2026-04-01T10:00:00Z", "month", 0, 3)).toBeNull();
  });
});

describe("billing labels", () => {
  it("names payment kinds, statuses and subscription statuses", () => {
    expect(["initial", "renewal", "proration", "refund"].map((k) => paymentKindLabel(k as never))).toEqual(["First payment", "Renewal", "Upgrade", "Refund"]);
    expect(["succeeded", "failed", "pending"].map((s) => paymentStatusLabel(s as never))).toEqual(["Paid", "Failed", "Pending"]);
    expect(["active", "past_due", "canceled", "trialing"].map((s) => subscriptionStatusLabel(s as never))).toEqual(["Active", "Past due", "Ended", "Trial"]);
    expect(refundStateLabel("full")).toBe("Refunded");
    expect(refundStateLabel("partial")).toBe("Partially refunded");
  });
});
