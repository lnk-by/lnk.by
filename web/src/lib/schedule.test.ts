import { describe, expect, it } from "vitest";
import { emptySchedule, isBranchUI, isSchedule, LOCAL_TZ, monthNames, scheduleSummary, scheduleToCEL, weekdayNames, zoneOffset, type Schedule } from "./schedule";

const base = (over: Partial<Schedule> = {}): Schedule => ({ ...emptySchedule("UTC"), zone: null, ...over });

describe("scheduleToCEL", () => {
  it("is empty (always) with no facets, all 7 days, an empty time window or a full year", () => {
    expect(scheduleToCEL(base())).toBe("");
    expect(scheduleToCEL(base({ days: [0, 1, 2, 3, 4, 5, 6] }))).toBe("");
    expect(scheduleToCEL(base({ time: { from: "09:00", to: "09:00" } }))).toBe("");
    expect(scheduleToCEL(base({ months: { from: 1, to: 12 } }))).toBe("");
  });

  it("renders days (deduped, sorted, in range) in UTC, a zone, or the visitor's zone", () => {
    expect(scheduleToCEL(base({ days: [5, 1, 1, 9] }))).toBe("now.getDayOfWeek() in [1, 5]");
    expect(scheduleToCEL(base({ days: [1], zone: "Asia/Jerusalem" }))).toBe('now.getDayOfWeek("Asia/Jerusalem") in [1]');
    expect(scheduleToCEL(base({ days: [1], zone: "Asia/Jerusalem", visitorZone: true }))).toBe("now.getDayOfWeek(tz) in [1]");
  });

  it("renders a time window, wrapping past midnight when to <= from", () => {
    const mod = "(now.getHours() * 60 + now.getMinutes())";
    expect(scheduleToCEL(base({ time: { from: "09:00", to: "17:30" } }))).toBe(`(${mod} >= 540 && ${mod} < 1050)`);
    expect(scheduleToCEL(base({ time: { from: "22:00", to: "06:00" } }))).toBe(`(${mod} >= 1320 || ${mod} < 360)`);
  });

  it("renders months 0-based, wrapping across New Year", () => {
    expect(scheduleToCEL(base({ months: { from: 6, to: 8 } }))).toBe("(now.getMonth() >= 5 && now.getMonth() <= 7)");
    expect(scheduleToCEL(base({ months: { from: 12, to: 2 } }))).toBe("(now.getMonth() >= 11 || now.getMonth() <= 1)");
  });

  it("renders an inclusive date window in the zone's offset of each date, ANDed with the rest", () => {
    const s = base({ days: [6], zone: "Asia/Jerusalem", dates: { from: "2026-01-10", to: "2026-07-31" } });
    expect(scheduleToCEL(s)).toBe(
      'now.getDayOfWeek("Asia/Jerusalem") in [6] && (now >= timestamp("2026-01-10T00:00:00+02:00") && now < timestamp("2026-08-01T00:00:00+03:00"))',
    );
  });
});

describe("schedule helpers", () => {
  it("zoneOffset falls back to +00:00", () => {
    expect(zoneOffset("2026-01-10", "UTC")).toBe("+00:00");
    expect(zoneOffset("2026-01-10", "Not/AZone")).toBe("+00:00");
    expect(zoneOffset("2026-01-10", "America/New_York")).toBe("-05:00");
  });

  it("type guards", () => {
    expect(isSchedule(base())).toBe(true);
    expect(isSchedule({ kind: "branch" })).toBe(false);
    expect(isSchedule(null)).toBe(false);
    expect(isBranchUI({ kind: "branch", v: 1, attrCel: "", schedule: null })).toBe(true);
  });
});

describe("scheduleSummary", () => {
  it("says always with no facets, and marks visitor time", () => {
    expect(scheduleSummary(base())).toBe("🕒 always");
    expect(scheduleSummary(base({ visitorZone: true }))).toBe("🕒 always (visitor time)");
  });

  it("collapses consecutive days into runs and joins the facets", () => {
    const s = base({ days: [1, 2, 3, 5, 5, 9], time: { from: "09:00", to: "17:30" }, months: { from: 6, to: 8 }, dates: { from: "2026-01-10", to: "2026-02-01" } });
    // newer ICU (Node 20+) puts a narrow no-break space before AM/PM
    expect(scheduleSummary(s).replace(/\u202f/g, " ")).toBe("🕒 Mon–Wed, Fri · 9 AM–5:30 PM · Jun–Aug · Jan 10–Feb 1");
  });

  it("names a single month and skips all days and a full year", () => {
    expect(scheduleSummary(base({ months: { from: 3, to: 3 }, days: [0, 1, 2, 3, 4, 5, 6] }))).toBe("🕒 Mar");
    expect(scheduleSummary(base({ months: { from: 1, to: 12 } }))).toBe("🕒 always");
  });

  it("lists localized weekday and month names", () => {
    expect(weekdayNames()).toEqual(["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"]);
    expect(monthNames()[0]).toBe("Jan");
    expect(monthNames()).toHaveLength(12);
  });

  it("defaults the empty schedule to the local zone", () => {
    expect(emptySchedule().zone).toBe(LOCAL_TZ);
  });
});
