import { describe, expect, it } from "vitest";
import { perVisitorPeriod, VISITOR_PERIOD_DAYS, VISITOR_PERIODS, visitorPeriodLabel } from "./visitors";

describe("visitor periods", () => {
  it("are ordered shortest first with growing day caps", () => {
    const days = VISITOR_PERIODS.map((p) => VISITOR_PERIOD_DAYS[p]);
    expect(days).toEqual([...days].sort((a, b) => a - b));
  });
  it("have labels", () => {
    expect(VISITOR_PERIODS.map(visitorPeriodLabel)).toEqual(["A day", "A week", "A month", "3 months", "A year"]);
    expect(VISITOR_PERIODS.map(perVisitorPeriod)).toEqual(["per day", "per week", "per month", "per 3 months", "per year"]);
    expect(visitorPeriodLabel("bogus" as never)).toBe("bogus");
    expect(perVisitorPeriod("bogus" as never)).toBe("bogus");
  });
});
