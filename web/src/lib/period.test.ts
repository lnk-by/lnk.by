import { describe, expect, it } from "vitest";
import { addDays, addYears, compareRange, datesIn, daysBetween, granularityOf, hourOfDay, localZone, points, presetLabel, presetRange, PRESETS, todayIn } from "./period";

describe("period", () => {
  it("does calendar arithmetic across month/year ends", () => {
    expect(addDays("2026-12-31", 1)).toBe("2027-01-01");
    expect(addDays("2024-03-01", -1)).toBe("2024-02-29");
    expect(daysBetween("2026-01-01", "2026-12-31")).toBe(364);
    expect(addYears("2024-02-29", 1)).toBe("2025-02-28");
    expect(addYears("2024-02-29", 4)).toBe("2028-02-29");
    expect(datesIn("2026-01-30", "2026-02-02")).toEqual(["2026-01-30", "2026-01-31", "2026-02-01", "2026-02-02"]);
    expect(datesIn("2026-01-01", "2026-12-31", 3)).toHaveLength(3);
  });

  it("finds the comparison range", () => {
    const r = { from: "2026-03-08", to: "2026-03-14" };
    expect(compareRange(r, "previous")).toEqual({ from: "2026-03-01", to: "2026-03-07" });
    expect(compareRange(r, "year")).toEqual({ from: "2025-03-08", to: "2025-03-14" });
    expect(compareRange(r, "custom", "2026-01-01")).toEqual({ from: "2026-01-01", to: "2026-01-07" });
    expect(compareRange(r, "custom")).toBeNull();
    expect(compareRange(r, "none")).toBeNull();
  });

  it("picks hours / days / weeks by length", () => {
    expect(granularityOf({ from: "2026-01-01", to: "2026-01-02" })).toBe("hour");
    expect(granularityOf({ from: "2026-01-01", to: "2026-01-03" })).toBe("day");
    expect(granularityOf({ from: "2026-01-01", to: "2026-04-30" })).toBe("day"); // 120 days
    expect(granularityOf({ from: "2026-01-01", to: "2026-05-01" })).toBe("week");
  });

  it("builds points", () => {
    const h = points({ from: "2026-01-01", to: "2026-01-01" }, "hour", {}, { "2026-01-01": [1, 2] });
    expect(h.values).toHaveLength(24);
    expect(h.values.slice(0, 3)).toEqual([1, 2, 0]);
    expect(h.ticks[0]).toBe("00"); // one day: hours only
    expect(h.ticks[6]).toBe("06");
    const h2 = points({ from: "2026-01-01", to: "2026-01-02" }, "hour");
    expect(h2.ticks[0]).toBe("01-01");
    expect(h2.ticks[24]).toBe("01-02");

    const d = points({ from: "2026-01-01", to: "2026-01-03" }, "day", { "2026-01-02": 5 });
    expect(d.values).toEqual([0, 5, 0]);

    // 10 days → a full week + a 3-day tail
    const w = points({ from: "2026-01-01", to: "2026-01-10" }, "week", { "2026-01-01": 1, "2026-01-07": 2, "2026-01-08": 4 });
    expect(w.labels).toEqual(["2026-01-01 – 2026-01-07", "2026-01-08 – 2026-01-10"]);
    expect(w.values).toEqual([3, 4]);
  });

  it("hourOfDay fills 24 slots", () => {
    const v = hourOfDay({ "00": 1, "23": 4 });
    expect(v).toHaveLength(24);
    expect(v[0]).toBe(1);
    expect(v[23]).toBe(4);
  });
});

describe("period presets and zones", () => {
  it("labels presets", () => {
    expect(PRESETS.map((p) => presetLabel(p.id))).toEqual(["Today", "7d", "30d", "90d", "12m"]);
    expect(presetLabel("custom")).toBe("custom");
  });

  it("gives today in a zone and falls back on a bad zone", () => {
    expect(todayIn("UTC")).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(todayIn("Not/AZone")).toBe(new Date().toISOString().slice(0, 10));
    expect(localZone()).not.toBe("");
  });

  it("builds preset ranges ending today", () => {
    const today = todayIn("UTC");
    expect(presetRange({ id: "today", days: 1 }, "UTC")).toEqual({ from: today, to: today });
    const r = presetRange({ id: "7d", days: 7 }, "UTC");
    expect(r.to).toBe(today);
    expect(daysBetween(r.from, r.to)).toBe(6);
  });

  it("thins day ticks but always labels the last day", () => {
    const d = points({ from: "2026-01-01", to: "2026-01-31" }, "day");
    expect(d.ticks[0]).toBe("01-01");
    expect(d.ticks[30]).toBe("01-31");
    expect(d.ticks.filter(Boolean).length).toBeLessThan(15);
  });
});
