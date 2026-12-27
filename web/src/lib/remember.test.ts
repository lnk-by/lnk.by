import { describe, expect, it } from "vitest";
import { describeRemember, fromParts, MAX_REMEMBER_SECONDS, toParts } from "./remember";

describe("remember the unlock for", () => {
  it("shows stored seconds in the largest unit that divides them", () => {
    expect(toParts(86400)).toEqual({ amount: "1", unit: "days" });
    expect(toParts(7 * 86400)).toEqual({ amount: "7", unit: "days" });
    expect(toParts(43200)).toEqual({ amount: "12", unit: "hours" });
    expect(toParts(5400)).toEqual({ amount: "90", unit: "minutes" });
    expect(toParts(0)).toEqual({ amount: "0", unit: "hours" });
    expect(toParts(90)).toEqual({ amount: "90", unit: "seconds" });
    expect(toParts(120)).toEqual({ amount: "2", unit: "minutes" });
  });

  it("turns the number and unit into seconds, empty meaning the default", () => {
    expect(fromParts({ amount: "", unit: "hours" })).toEqual({ seconds: null });
    expect(fromParts({ amount: "  ", unit: "days" })).toEqual({ seconds: null });
    expect(fromParts({ amount: "0", unit: "days" })).toEqual({ seconds: 0 });
    expect(fromParts({ amount: "12", unit: "hours" })).toEqual({ seconds: 43200 });
    expect(fromParts({ amount: "30", unit: "minutes" })).toEqual({ seconds: 1800 });
    expect(fromParts({ amount: "45", unit: "seconds" })).toEqual({ seconds: 45 });
    expect(fromParts({ amount: "365", unit: "days" })).toEqual({ seconds: MAX_REMEMBER_SECONDS });
  });

  it("rejects what the server would", () => {
    for (const amount of ["-1", "1.5", "abc", "1e3"]) {
      expect(fromParts({ amount, unit: "hours" })).toHaveProperty("error");
    }
    expect(fromParts({ amount: "366", unit: "days" })).toHaveProperty("error");
    expect(fromParts({ amount: "8761", unit: "hours" })).toHaveProperty("error");
    expect(fromParts({ amount: String(MAX_REMEMBER_SECONDS + 1), unit: "seconds" })).toHaveProperty("error");
  });

  it("round-trips", () => {
    for (const s of [0, 1, 45, 60, 90, 1800, 3600, 43200, 86400, 30 * 86400, MAX_REMEMBER_SECONDS]) {
      expect(fromParts(toParts(s))).toEqual({ seconds: s });
    }
  });

  it("describes a duration", () => {
    expect(describeRemember(43200)).toBe("12 hours");
    expect(describeRemember(2 * 86400)).toBe("2 days"); // (plural forms load with the app catalog)
    expect(describeRemember(5400)).toBe("90 minutes");
    expect(describeRemember(45)).toBe("45 seconds");
    expect(describeRemember(0)).toBe("ask every time");
  });
});
