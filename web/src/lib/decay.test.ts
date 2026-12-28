import { describe, expect, it } from "vitest";
import { cumulativeShare, halfLife } from "./decay";

describe("decay", () => {
  it("finds the age by which half the clicks happened", () => {
    expect(halfLife([10, 0, 0])).toBe(0);
    expect(halfLife([4, 4, 2])).toBe(1); // 4 < 5, 8 >= 5
    expect(halfLife([1, 1, 1, 1])).toBe(1); // exactly half by age 1
    expect(halfLife([0, 0, 0, 7])).toBe(3);
    expect(halfLife([0, 0])).toBeNull();
    expect(halfLife([])).toBeNull();
  });

  it("accumulates shares", () => {
    expect(cumulativeShare([2, 1, 1])).toEqual([0.5, 0.75, 1]);
    expect(cumulativeShare([0, 0])).toEqual([0, 0]);
  });
});
