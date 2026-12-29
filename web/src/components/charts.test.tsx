// @vitest-environment jsdom
// svgcharts (delta, SeriesChart table/legend/tooltip, RankedCompare, Heatmap) and the CSS bar charts.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { BarChart, RankedBars, ranked } from "./charts";
import { delta, DeltaChip, Heatmap, RankedCompare, SeriesChart, type Series } from "./svgcharts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

beforeAll(() => {
  globalThis.ResizeObserver ??= class { observe() {} disconnect() {} unobserve() {} } as unknown as typeof ResizeObserver;
});

let host: HTMLDivElement | null = null;
afterEach(() => { host?.remove(); host = null; });

function render(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(node));
  return host;
}
const click = (el: Element | null) => act(() => { (el as HTMLElement).click(); });
const button = (h: Element, text: string) => [...h.querySelectorAll("button")].find((b) => b.textContent === text) ?? null;
// React listens for pointer events by type; jsdom's MouseEvent carries clientX.
const pointer = (el: Element, type: string, clientX = 0) =>
  act(() => { el.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX })); });

describe("delta", () => {
  it("compares with the previous value", () => {
    expect(delta(5, undefined)).toBeNull();
    expect(delta(0, 0)).toEqual({ text: "0%", dir: "flat" });
    expect(delta(3, 0)).toEqual({ text: "new", dir: "up" });
    expect(delta(150, 100)).toEqual({ text: "+50%", dir: "up" });
    expect(delta(95, 100)).toEqual({ text: "−5%", dir: "down" });
    expect(delta(1001, 1000)).toEqual({ text: "0%", dir: "flat" });
  });

  it("colours an inverted chip the other way", () => {
    const h = render(<><DeltaChip cur={2} prev={1} invert /><DeltaChip cur={1} prev={2} /><DeltaChip cur={1} /></>);
    const chips = [...h.querySelectorAll(".delta")];
    expect(chips.map((c) => c.className)).toEqual(["delta delta-down", "delta delta-down"]);
    expect(chips[0].textContent).toBe("▲ +100%");
    expect(chips[0].getAttribute("title")).toBe("previous: 1");
  });
});

describe("SeriesChart", () => {
  const labels = ["2026-01-01", "2026-01-02", "2026-01-03"];
  const cur: Series = { id: "cur", label: "This period", values: [1, 4, 2] };
  const prev: Series = { id: "prev", label: "Previous", values: [2, 2, 2], compare: true, pointLabels: ["2025-12-29", "2025-12-30", "2025-12-31"] };

  it("shows the empty text when every value is zero", () => {
    const h = render(<SeriesChart labels={labels} series={[{ ...cur, values: [0, 0, 0] }]} emptyText="Nothing" />);
    expect(h.querySelector(".chart-empty")?.textContent).toBe("Nothing");
    expect(h.querySelector("svg[role=img]")).toBeNull();
  });

  it("has a legend for two series and switches to a table of the values", () => {
    const h = render(<SeriesChart labels={labels} series={[cur, prev]} />);
    expect([...h.querySelectorAll(".chart-legend-item")].map((e) => e.textContent)).toEqual(["This period", "Previous"]);
    expect(h.querySelector("svg[role=img]")?.getAttribute("aria-label")).toContain("over 3 points");
    click(button(h, "Table"));
    const rows = [...h.querySelectorAll("tbody tr")].map((r) => [...r.querySelectorAll("td")].map((c) => c.textContent));
    expect(rows).toEqual([["2026-01-01", "1", "2"], ["2026-01-02", "4", "2"], ["2026-01-03", "2", "2"]]);
    expect(h.querySelector("thead th")?.textContent).toBe("Period");
    expect(h.querySelectorAll("tbody tr")[0].querySelectorAll("td")[2].getAttribute("title")).toBe("2025-12-29");
    click(button(h, "Chart"));
    expect(h.querySelector("table")).toBeNull();
  });

  it("shows a tooltip for the point under the pointer, with the comparison's own date", () => {
    const h = render(<SeriesChart labels={labels} series={[cur, prev]} />);
    const plot = h.querySelector("rect[fill=transparent]")!;
    pointer(plot, "pointermove", 275); // the middle of a 550px plot → point 1
    const tip = h.querySelector(".chart-tip")!;
    expect(tip.querySelector(".chart-tip-head")?.textContent).toBe("2026-01-02 · this period");
    const rows = [...tip.querySelectorAll(".chart-tip-row")].map((r) => r.textContent);
    expect(rows).toEqual(["This period4", "Previous · 2025-12-302"]);
    expect(h.querySelectorAll("circle")).toHaveLength(2);
    pointer(plot, "pointerout");
    pointer(plot, "pointerleave");
    expect(h.querySelector(".chart-tip")).toBeNull();
  });

  it("totals a stacked chart in the tooltip and draws bars per series", () => {
    const a: Series = { id: "a", label: "A", values: [1, 2, 3] };
    const b: Series = { id: "b", label: "B", values: [3, 2, 1], slot: 2 };
    const h = render(<SeriesChart kind="stacked" labels={labels} series={[a, b]} />);
    pointer(h.querySelector("rect[fill=transparent]")!, "pointermove", 0);
    const total = [...h.querySelectorAll(".chart-tip-row")].pop()!;
    expect(total.textContent).toBe("Total4");
    host?.remove();
    const bars = render(<SeriesChart kind="bar" labels={labels} series={[a, b]} ticks={["01", undefined, "03"]} />);
    expect(bars.querySelectorAll("path[fill^='var(--series']")).toHaveLength(6);
    expect([...bars.querySelectorAll("text.axis")].map((t) => t.textContent)).toEqual(expect.arrayContaining(["01", "03"]));
    pointer(bars.querySelector("rect[fill=transparent]")!, "pointermove", 549);
    expect(bars.querySelector(".chart-tip-head")?.textContent).toBe("2026-01-03");
    expect(bars.querySelectorAll("circle")).toHaveLength(0); // bars have no crosshair dots
  });

  it("uses the caller's legend and abbreviates large axis values", () => {
    const h = render(<SeriesChart labels={labels} series={[{ ...cur, values: [1000, 2500, 12000] }]} legend={<i className="mine">L</i>} actions={<b className="act" />} />);
    expect(h.querySelector(".mine")).not.toBeNull();
    expect(h.querySelector(".act")).not.toBeNull();
    expect([...h.querySelectorAll("text.axis")].map((t) => t.textContent)).toContain("15k");
  });
});

describe("RankedCompare", () => {
  const rows = Array.from({ length: 12 }, (_, i) => ({ key: `k${i}`, label: `L${i}`, value: i + 1, prev: i === 11 ? 6 : undefined }));

  it("shows the top rows, then all on request, with shares and change chips", () => {
    const h = render(<RankedCompare rows={rows} total={78} />);
    expect(h.querySelectorAll(".hbar")).toHaveLength(10);
    expect(h.querySelector(".hbar-label")?.textContent).toBe("L11");
    expect(h.querySelector(".hbar-value")?.textContent).toBe("12 · 15%");
    expect(h.querySelector(".delta")?.textContent).toBe("▲ +100%");
    expect(h.querySelectorAll(".hbar-prev")).toHaveLength(1);
    click(button(h, "Show all 12"));
    expect(h.querySelectorAll(".hbar")).toHaveLength(12);
    click(button(h, "Show fewer"));
    expect(h.querySelectorAll(".hbar")).toHaveLength(10);
  });

  it("picks a row and shows the picked one pressed", () => {
    const onPick = vi.fn();
    const h = render(<RankedCompare rows={rows.slice(0, 2)} onPick={onPick} picked={(k) => k === "k1"} />);
    const pressed = h.querySelector("button[aria-pressed=true]")!;
    expect(pressed.textContent).toBe("L1");
    expect(pressed.getAttribute("title")).toBe("Remove this filter");
    click(pressed);
    expect(onPick).toHaveBeenCalledWith("k1");
  });

  it("says when there is nothing", () => {
    expect(render(<RankedCompare rows={[]} />).textContent).toBe("No data in this period");
  });
});

describe("Heatmap", () => {
  const rowsL = ["Mon", "Tue"];
  const cells = [Array.from({ length: 24 }, (_, h) => (h === 9 ? 5 : 0)), Array.from({ length: 24 }, (_, h) => (h === 23 ? 1 : 0))];
  const step = (n: number, max: number) => (n === 0 ? 0 : Math.ceil((n / max) * 5));

  it("colours cells by step and reads out the pointed cell", () => {
    const h = render(<Heatmap rows={rowsL} cells={cells} step={step} unit="visits" />);
    const mon = h.querySelectorAll(".heat-row")[0].querySelectorAll(".heat-cell");
    expect(mon).toHaveLength(24);
    expect(mon[9].className).toContain("heat-5");
    expect(mon[8].className).toContain("heat-0");
    expect(h.querySelector(".heat-readout")?.textContent).toBe("Point at a cell to see its clicks");
    const tue23 = h.querySelectorAll(".heat-row")[1].querySelectorAll(".heat-cell")[23];
    pointer(tue23, "pointerover");
    expect(h.querySelector(".heat-readout")?.textContent).toBe("Tue · 23:00–00:001 visits");
    expect(tue23.className).toContain("hover");
  });

  it("switches to a table and says when there are no clicks", () => {
    const h = render(<Heatmap rows={rowsL} cells={cells} step={step} />);
    click(button(h, "Table"));
    const r9 = h.querySelectorAll("tbody tr")[9];
    expect([...r9.querySelectorAll("td")].map((c) => c.textContent)).toEqual(["09:00", "5", "0"]);
    host?.remove();
    const empty = render(<Heatmap rows={rowsL} cells={[[0], [0]]} step={step} emptyText="Quiet" />);
    expect(empty.querySelector(".chart-empty")?.textContent).toBe("Quiet");
    expect(empty.querySelector(".heat-legend")).toBeNull();
  });
});

describe("CSS charts", () => {
  it("ranks a map, optionally the top N", () => {
    expect(ranked({ a: 1, b: 3, c: 2 })).toEqual([{ label: "b", value: 3 }, { label: "c", value: 2 }, { label: "a", value: 1 }]);
    expect(ranked({ a: 1, b: 3, c: 2 }, 1)).toEqual([{ label: "b", value: 3 }]);
  });

  it("scales bars to the max and marks the last", () => {
    const h = render(<BarChart data={[{ label: "a", value: 1, tick: "x" }, { label: "b", value: 4 }]} minWidth={300} tone="danger" />);
    const fills = [...h.querySelectorAll<HTMLElement>(".vbar-fill")];
    expect(fills.map((f) => f.style.height)).toEqual(["25%", "100%"]);
    expect(fills[1].dataset.last).toBe("true");
    expect(h.querySelector(".vbars-danger")).not.toBeNull();
    expect(h.querySelector(".vbar-tick")?.textContent).toBe("x");
    host?.remove();
    const r = render(<RankedBars data={[{ label: "DE", value: 2 }, { label: "FR", value: 1 }]} />);
    expect([...r.querySelectorAll<HTMLElement>(".hbar-fill")].map((f) => f.style.width)).toEqual(["100%", "50%"]);
    host?.remove();
    expect(render(<BarChart data={[]} />).textContent).toBe("No data yet");
    host?.remove();
    expect(render(<RankedBars data={[]} emptyText="none" />).textContent).toBe("none");
  });
});
