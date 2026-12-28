import { describe, expect, it } from "vitest";
import { inputsOf, limitToInput, NO_LIMIT, parseLimitInput, parseLimits, reachedPeriods, usageWithLimits } from "./clickLimits";

describe("click limits", () => {
  it("shows an unset limit as a blank field", () => {
    expect(limitToInput(NO_LIMIT)).toBe("");
    expect(limitToInput(0)).toBe("");
    expect(limitToInput(undefined)).toBe("");
    expect(limitToInput(1000)).toBe("1000");
    expect(inputsOf({ totalLimit: 1000, dailyLimit: NO_LIMIT, hourlyLimit: 5 })).toEqual({ total: "1000", day: "", hour: "5" });
    expect(inputsOf(null)).toEqual({ total: "", day: "", hour: "" });
  });

  it("sends blank as 0 (no limit) and accepts positive whole numbers only", () => {
    expect(parseLimitInput("")).toEqual({ value: 0 });
    expect(parseLimitInput("  ")).toEqual({ value: 0 });
    expect(parseLimitInput(" 12 ")).toEqual({ value: 12 });
    for (const bad of ["0", "-1", "1.5", "1e3", "abc", "2147483647", "99999999999"]) {
      expect(parseLimitInput(bad), bad).toEqual({ error: true });
    }
    expect(parseLimitInput("2147483646")).toEqual({ value: 2147483646 });
  });

  it("parses the three fields into request values or names the bad one", () => {
    expect(parseLimits({ total: "1000", day: "", hour: "10" })).toEqual({ limits: { totalLimit: 1000, dailyLimit: 0, hourlyLimit: 10 } });
    expect(parseLimits({ total: "", day: "0", hour: "x" })).toEqual({ invalid: "day" });
  });

  it("finds the used-up limits", () => {
    expect(reachedPeriods(undefined)).toEqual([]);
    expect(reachedPeriods({ total: { used: 312, limit: 1000 } })).toEqual([]);
    expect(reachedPeriods({ total: { used: 1000, limit: 1000 }, hour: { used: 3, limit: 3 }, day: { used: 3, limit: 50 } })).toEqual(["total", "hour"]);
  });

  it("keeps the counted use when the limits change", () => {
    const prev = { total: { used: 7, limit: 10 }, day: { used: 2, limit: 5 } };
    expect(usageWithLimits(prev, { totalLimit: 20, dailyLimit: NO_LIMIT, hourlyLimit: 4 })).toEqual({
      total: { used: 7, limit: 20 },
      hour: { used: 0, limit: 4 },
    });
    expect(usageWithLimits(prev, { totalLimit: NO_LIMIT, dailyLimit: NO_LIMIT, hourlyLimit: NO_LIMIT })).toBeUndefined();
  });
});
