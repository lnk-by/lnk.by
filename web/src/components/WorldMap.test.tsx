// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { WorldMap, plotted } from "./WorldMap";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
afterEach(() => { host?.remove(); host = null; });

function render(el: React.ReactElement) {
  host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  act(() => root.render(el));
  return host;
}

describe("WorldMap drill-down", () => {
  it("clicking a country with clicks picks it; one without clicks does nothing", () => {
    const onPick = vi.fn();
    const el = render(<WorldMap byCountry={{ DE: 5, FR: 2 }} onPick={onPick} picked={() => false} />);
    act(() => el.querySelector<SVGPathElement>('path[id="DE"]')!.dispatchEvent(new MouseEvent("click", { bubbles: true })));
    expect(onPick).toHaveBeenCalledWith("DE");
    act(() => el.querySelector<SVGPathElement>('path[id="US"]')!.dispatchEvent(new MouseEvent("click", { bubbles: true })));
    expect(onPick).toHaveBeenCalledTimes(1);
  });

  it("outlines the highlighted country (drawn last, the rest faded) and keeps it on the click scale", () => {
    const el = render(<WorldMap byCountry={{ DE: 5, FR: 2 }} onPick={() => {}} picked={(c) => c === "DE"} />);
    const de = el.querySelector<SVGPathElement>('path[id="DE"]')!;
    expect(de.classList.contains("picked")).toBe(true);
    expect(de.classList.contains("heat-5")).toBe(true); // its fill still says how many clicks
    expect(de.parentNode!.lastElementChild).toBe(de); // its outline isn't hidden under the neighbours'
    expect(el.querySelector(".worldmap")!.classList.contains("has-picked")).toBe(true);
    expect(el.querySelector<SVGPathElement>('path[id="FR"]')!.classList.contains("picked")).toBe(false);
  });

  it("moves the highlight when the picked country changes, and drops it when none is", () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    act(() => root.render(<WorldMap byCountry={{ DE: 5, FR: 2 }} picked={(c) => c === "DE"} />));
    act(() => root.render(<WorldMap byCountry={{ DE: 5, FR: 2 }} picked={(c) => c === "FR"} />));
    expect(host.querySelector('path[id="DE"]')!.classList.contains("picked")).toBe(false);
    expect(host.querySelector('path[id="FR"]')!.classList.contains("picked")).toBe(true);
    act(() => root.render(<WorldMap byCountry={{ DE: 5, FR: 2 }} picked={() => false} />));
    expect(host.querySelector("path.picked")).toBeNull();
    expect(host.querySelector(".worldmap")!.classList.contains("has-picked")).toBe(false);
    act(() => root.unmount());
    host.remove();
  });

  it("without onPick nothing is clickable", () => {
    const el = render(<WorldMap byCountry={{ DE: 5 }} />);
    expect(el.querySelector('path.pickable')).toBeNull();
  });
});

describe("WorldMap colour scale", () => {
  it("tints countries on the weekday × hour heatmap's steps (square root, 1..5), none for no clicks", () => {
    const el = render(<WorldMap byCountry={{ US: 100, DE: 25, FR: 1, UNKNOWN: 500 }} />);
    const step = (c: string) => [...el.querySelector(`path[id="${c}"]`)!.classList].find((k) => k.startsWith("heat-"));
    expect(step("US")).toBe("heat-5");
    expect(step("DE")).toBe("heat-3"); // sqrt(.25) * 5 = 2.5 -> 3, as heatStep
    expect(step("FR")).toBe("heat-1");
    expect(step("IT")).toBeUndefined();
  });

  it("UNKNOWN (and zero counts) are not plotted and do not set the scale's top", () => {
    expect(plotted({ US: 4, UNKNOWN: 99, DE: 0, xx: 3 })).toEqual({ counts: { US: 4 }, max: 4 });
    expect(plotted(undefined)).toEqual({ counts: {}, max: 0 });
  });

  it("shows the fewer → more legend and a readout of the country under the pointer", () => {
    const el = render(<WorldMap byCountry={{ DE: 1234 }} />);
    expect(el.querySelectorAll(".heat-legend .heat-cell")).toHaveLength(5);
    expect(el.querySelector(".heat-readout")!.textContent).toContain("Point at a country");
    act(() => el.querySelector('path[id="DE"]')!.dispatchEvent(new MouseEvent("pointerover", { bubbles: true })));
    expect(el.querySelector(".heat-readout")!.textContent).toMatch(/Germany.*1,234 clicks/);
    expect(el.querySelector('path[id="DE"] title')!.textContent).toBe("Germany: 1,234 clicks");
  });

  it("with no known country it still shows the (grey) map, with the note, and no legend", () => {
    const el = render(<WorldMap byCountry={{ UNKNOWN: 7 }} emptyText="no countries known" />);
    expect(el.querySelector(".worldmap svg")).not.toBeNull();
    expect(el.textContent).toContain("no countries known");
    expect(el.querySelector(".heat-legend")).toBeNull();
    expect(el.querySelector('path[class*="heat-"]')).toBeNull();
  });
});
