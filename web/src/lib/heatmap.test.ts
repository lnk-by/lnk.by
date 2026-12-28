import { describe, expect, it } from "vitest";
import { heatStep, rowDays, weekHourGrid, weekStartFor, weekdayOf } from "./heatmap";

describe("heatmap", () => {
  it("knows weekdays of calendar dates", () => {
    expect(weekdayOf("2026-12-28")).toBe(1); // a Monday
    expect(weekdayOf("2026-12-27")).toBe(0);
  });

  it("buckets dates into weekday rows from the week start", () => {
    const byHourDate = {
      "2026-12-27": hours({ 9: 2 }), // Sunday
      "2026-12-28": hours({ 9: 1, 23: 4 }), // Monday
      "2026-12-21": hours({ 23: 1 }), // the Monday before
    };
    const mon = weekHourGrid(byHourDate, 1);
    expect(mon[0][23]).toBe(5); // Monday first: two Mondays summed
    expect(mon[0][9]).toBe(1);
    expect(mon[6][9]).toBe(2); // Sunday last
    const sun = weekHourGrid(byHourDate, 0);
    expect(sun[0][9]).toBe(2);
    expect(sun[1][23]).toBe(5);
    expect(rowDays(1)).toEqual([1, 2, 3, 4, 5, 6, 0]);
    expect(rowDays(0)).toEqual([0, 1, 2, 3, 4, 5, 6]);
    expect(weekHourGrid({}, 1).flat().every((n) => n === 0)).toBe(true);
  });

  it("starts the week as the locale does", () => {
    expect(weekStartFor("he")).toBe(0);
    expect(weekStartFor("en-US")).toBe(0);
    expect(weekStartFor("ru")).toBe(1);
    expect(weekStartFor("en-GB")).toBe(1);
    expect(weekStartFor("not a locale!")).toBe(1);
  });

  it("steps colours on a square-root scale, 0 only for none", () => {
    expect(heatStep(0, 100)).toBe(0);
    expect(heatStep(1, 100)).toBe(1);
    expect(heatStep(100, 100)).toBe(5);
    expect(heatStep(25, 100)).toBe(3); // sqrt(.25)*5 = 2.5 -> 3
    expect(heatStep(5, 0)).toBe(0);
  });
});

function hours(m: Record<number, number>): number[] {
  return Array.from({ length: 24 }, (_, h) => m[h] ?? 0);
}
