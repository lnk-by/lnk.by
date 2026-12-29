import { describe, expect, it } from "vitest";
import { availablePeriods, barState, cellText, clicksCell, inputsOf, limitToInput, linkClicks, NO_LIMIT, parseLimitInput, parseLimits, pickPeriod, reachedPeriods, sortValue, tooltipPeriods, usageWithLimits, warnPeriods } from "./clickLimits";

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

describe("Clicks column periods", () => {
  const counts = {
    totals: { a: 1240, b: 7, c: 0 },
    today: { a: 37, b: 2 },
    hour: { a: 3, b: 0 },
    limits: { a: { total: { used: 1240, limit: 5000 }, day: { used: 37, limit: 100 } } },
  };

  it("offers the periods the plan's answer carries: daily stats add today, hourly this hour", () => {
    expect(availablePeriods(counts)).toEqual(["total", "day", "hour"]); // statsLevel 3 (or a superadmin)
    expect(availablePeriods({ today: {} })).toEqual(["total", "day"]); // statsLevel 2
    expect(availablePeriods({})).toEqual(["total"]); // statsLevel 0-1
    expect(availablePeriods(null)).toEqual(["total"]);
  });

  it("remembers the period only while the plan gives it", () => {
    expect(pickPeriod("hour", ["total", "day", "hour"])).toBe("hour");
    expect(pickPeriod("hour", ["total", "day"])).toBe("total");
    expect(pickPeriod("junk", ["total"])).toBe("total");
    expect(pickPeriod(null, ["total", "day"])).toBe("total");
  });

  it("takes a period's count from its limit when it has one, else from the plan's counts", () => {
    expect(linkClicks(counts, "a", counts.limits.a)).toEqual({ total: 1240, day: 37, hour: 3, usage: counts.limits.a });
    expect(linkClicks(counts, "c")).toEqual({ total: 0, day: 0, hour: 0, usage: undefined });
    // a plan without hourly stats: the hour is unknown, unless the link has an hourly limit
    const daily = { totals: { a: 5 }, today: { a: 2 }, limits: {} };
    expect(linkClicks(daily, "a")).toEqual({ total: 5, day: 2, hour: undefined, usage: undefined });
    expect(linkClicks(daily, "a", { hour: { used: 1, limit: 4 } }).hour).toBe(1);
    expect(linkClicks(null, "a")).toEqual({ total: undefined, day: undefined, hour: undefined, usage: undefined });
  });

  it("colors the bar amber from 80% and red when used up", () => {
    expect(barState(79, 100)).toBe("ok");
    expect(barState(80, 100)).toBe("warn");
    expect(barState(99, 100)).toBe("warn");
    expect(barState(100, 100)).toBe("full");
    expect(barState(120, 100)).toBe("full");
  });

  it("shows 'used / limit' with a bar for a limited period, the bare count otherwise", () => {
    const lc = linkClicks(counts, "a", counts.limits.a);
    expect(clicksCell(lc, "day")).toEqual({ count: 37, limit: 100, fill: 0.37, state: "ok" });
    expect(cellText(clicksCell(lc, "day"))).toBe("37 / 100");
    expect(cellText(clicksCell(lc, "total"), (n) => n.toLocaleString("en-US"))).toBe("1,240 / 5,000");
    expect(clicksCell(lc, "hour")).toEqual({ count: 3 });
    expect(cellText(clicksCell(lc, "hour"))).toBe("3");
    expect(cellText(clicksCell({}, "hour"))).toBe("—");
    expect(clicksCell({ usage: { hour: { used: 9, limit: 5 } } }, "hour").fill).toBe(1);
  });

  it("warns about another period's limit at 80% or more", () => {
    const usage = { total: { used: 10, limit: 1000 }, day: { used: 85, limit: 100 }, hour: { used: 5, limit: 5 } };
    expect(warnPeriods(usage, "total")).toEqual(["day", "hour"]);
    expect(warnPeriods(usage, "day")).toEqual(["hour"]);
    expect(warnPeriods({ total: { used: 10, limit: 1000 } }, "day")).toEqual([]);
    expect(warnPeriods(undefined, "total")).toEqual([]);
  });

  it("lists in the tooltip the periods the plan gives and any with a limit", () => {
    const lc = linkClicks({ totals: { a: 9 }, limits: {} }, "a", { hour: { used: 2, limit: 4 } });
    expect(tooltipPeriods(lc, ["total"])).toEqual([
      { p: "total", cell: { count: 9 } },
      { p: "hour", cell: { count: 2, limit: 4, fill: 0.5, state: "ok" } },
    ]);
  });

  it("sorts by the chosen period, unknown counts last", () => {
    const lc = linkClicks(counts, "b");
    expect(sortValue(lc, "total")).toBe(7);
    expect(sortValue(lc, "day")).toBe(2);
    expect(sortValue(lc, "hour")).toBe(0);
    expect(sortValue({ total: 4 }, "hour")).toBe(-1);
    expect(sortValue(undefined, "total")).toBe(-1);
  });
});
