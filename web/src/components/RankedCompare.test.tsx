// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { RankedCompare } from "./svgcharts";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
afterEach(() => { host?.remove(); host = null; });

// "(other)" (the long tail) is shown but not offered as a filter; real values are buttons.
it("does not make the Other row a filter", () => {
  host = document.createElement("div");
  document.body.appendChild(host);
  const onPick = vi.fn();
  act(() => createRoot(host!).render(
    <RankedCompare rows={[{ key: "x.com", label: "x.com", value: 5 }, { key: "(other)", label: "Other", value: 9 }]} onPick={onPick} />,
  ));
  const buttons = [...host.querySelectorAll("button.hbar-pick")].map((b) => b.textContent);
  expect(buttons).toEqual(["x.com"]);
  expect(host.textContent).toContain("Other");
});
