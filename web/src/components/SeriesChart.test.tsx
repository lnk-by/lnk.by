// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, expect, it } from "vitest";
import { SeriesChart } from "./svgcharts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

beforeAll(() => {
  globalThis.ResizeObserver ??= class { observe() {} disconnect() {} unobserve() {} } as unknown as typeof ResizeObserver;
});

let host: HTMLDivElement | null = null;
afterEach(() => { host?.remove(); host = null; });

function render(kind: "line" | "stacked") {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(
    <SeriesChart kind={kind} labels={["a", "b", "c"]}
      series={[{ id: "x", label: "X", values: [10, 30, 20] }, { id: "y", label: "Y", values: [20, 50, 40], slot: 2 }]} />,
  ));
  const axis = [...host.querySelectorAll("text.axis")].map((e) => Number(e.textContent));
  return { top: Math.max(...axis), filled: host.querySelectorAll("path[fill^='var(--series']").length };
}

// Stacked areas scale to the total of each point (30+50) and fill each series; lines scale to the largest value.
it("scales a stacked chart to the totals", () => {
  const stacked = render("stacked");
  expect(stacked.top).toBeGreaterThanOrEqual(80);
  expect(stacked.filled).toBe(2);
  host?.remove();
  const lines = render("line");
  expect(lines.top).toBeLessThan(80);
  expect(lines.filled).toBe(0);
});
