import { describe, expect, it } from "vitest";
import { noBillingFilters, toQuery } from "./billing";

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
