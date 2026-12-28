import { describe, expect, it } from "vitest";
import { splitConditions, splitTotals } from "./split";

describe("splitConditions", () => {
  it("writes cumulative rnd tests, so every share is exact under first-match", () => {
    expect(splitConditions([{ split: 30, group: "" }, { split: 30, group: "" }, { split: null, group: "" }])).toEqual([
      "rnd < 0.3",
      "rnd < 0.6",
      null,
    ]);
  });

  it("splits each group of rules with the same other conditions separately", () => {
    const rows = [
      { split: 50, group: 'country == "IL"|' },
      { split: 20, group: "|" },
      { split: 50, group: 'country == "IL"|' },
    ];
    expect(splitConditions(rows)).toEqual(["rnd < 0.5", "rnd < 0.2", "rnd < 1.0"]);
    expect(splitTotals(rows)).toEqual([
      { group: 'country == "IL"|', total: 100 },
      { group: "|", total: 20 },
    ]);
  });

  it("keeps a valid double literal and caps at 100%", () => {
    expect(splitConditions([{ split: 100, group: "" }])).toEqual(["rnd < 1.0"]);
    expect(splitConditions([{ split: 80, group: "" }, { split: 40, group: "" }])).toEqual(["rnd < 0.8", "rnd < 1.0"]);
    expect(splitTotals([{ split: 80, group: "" }, { split: 40, group: "" }])).toEqual([{ group: "", total: 120 }]);
    expect(splitConditions([{ split: 33, group: "" }, { split: 33, group: "" }])).toEqual(["rnd < 0.33", "rnd < 0.66"]);
  });
});
