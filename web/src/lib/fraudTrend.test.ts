import { describe, expect, it } from "vitest";
import { fraudPoints, OTHER, type FraudDay } from "./fraudTrend";

describe("fraudPoints", () => {
  it("zero-fills the window and splits it by detector, busiest first", () => {
    const data: FraudDay[] = [
      { date: "2026-06-01", count: 9, by: { heuristic: 9 } }, // before the window
      { date: "2026-06-02", count: 3, by: { webrisk: 1, heuristic: 2 } },
      { date: "2026-06-04", count: 2, by: { webrisk: 2 } },
    ];
    const p = fraudPoints(data, "2026-06-02", "2026-06-05");
    expect(p.labels).toEqual(["2026-06-02", "2026-06-03", "2026-06-04", "2026-06-05"]);
    expect(p.total).toBe(5);
    expect(p.series).toEqual([
      { detector: "webrisk", slot: 1, values: [1, 0, 2, 0] },
      { detector: "heuristic", slot: 2, values: [2, 0, 0, 0] },
    ]);
  });

  it("sums the detectors past the palette into one grey series", () => {
    const by = { a: 6, b: 5, c: 4, d: 3, e: 2, f: 1 };
    const p = fraudPoints([{ date: "2026-06-02", count: 21, by }], "2026-06-02", "2026-06-02");
    expect(p.series.map((s) => [s.detector, s.slot])).toEqual([["a", 1], ["b", 2], ["c", 3], ["d", 4], [OTHER, 0]]);
    expect(p.series[4].values).toEqual([3]);
  });

  it("keeps a fifth detector as its own series rather than an 'other' of one", () => {
    const p = fraudPoints([{ date: "2026-06-02", count: 5, by: { a: 1, b: 1, c: 1, d: 1, e: 1 } }], "2026-06-02", "2026-06-02");
    expect(p.series.map((s) => s.detector)).toEqual(["a", "b", "c", "d", "e"]);
  });

  it("reads a day without a breakdown as unattributed, and an empty window as no series", () => {
    expect(fraudPoints([{ date: "2026-06-02", count: 4 }], "2026-06-02", "2026-06-02").series).toEqual([
      { detector: "", slot: 1, values: [4] },
    ]);
    const empty = fraudPoints([], "2026-06-01", "2026-06-30");
    expect(empty.series).toEqual([]);
    expect(empty.labels).toHaveLength(30);
    expect(empty.ticks.filter(Boolean).length).toBeLessThanOrEqual(9);
  });
});
