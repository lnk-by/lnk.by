// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { WorldMap } from "./WorldMap";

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

  it("marks the picked country (as the list does) and leaves the others on the click scale", () => {
    const el = render(<WorldMap byCountry={{ DE: 5, FR: 2 }} onPick={() => {}} picked={(c) => c === "DE"} />);
    const de = el.querySelector<SVGPathElement>('path[id="DE"]')!;
    expect(de.classList.contains("picked")).toBe(true);
    expect(de.style.fill).toContain("coral");
    expect(el.querySelector<SVGPathElement>('path[id="FR"]')!.classList.contains("picked")).toBe(false);
  });

  it("without onPick nothing is clickable", () => {
    const el = render(<WorldMap byCountry={{ DE: 5 }} />);
    expect(el.querySelector('path.pickable')).toBeNull();
  });
});
