import { describe, expect, it } from "vitest";
import { minorToInput, noBillingFilters, parseMinorAmount, refundState, toQuery } from "./billing";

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
