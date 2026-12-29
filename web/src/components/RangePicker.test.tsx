// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { daysAgoUTC, RangePicker, todayUTC } from "./RangePicker";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(max?: string) {
  const setFrom = vi.fn();
  const setTo = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  const presets = [
    { label: "7d", from: "2026-01-01", to: "2026-01-07" },
    { label: "30d", from: "2025-12-09", to: "2026-01-07", disabled: true, title: "Upgrade" },
  ];
  act(() => root!.render(<RangePicker from="2026-01-01" to="2026-01-07" setFrom={setFrom} setTo={setTo} presets={presets} max={max} />));
  return { setFrom, setTo };
}

it("bounds the inputs and reports edits", () => {
  const { setFrom, setTo } = render("2026-02-01");
  const [from, to] = [...host!.querySelectorAll("input")] as HTMLInputElement[];
  expect(from.max).toBe("2026-01-07");
  expect(to.min).toBe("2026-01-01");
  expect(to.max).toBe("2026-02-01");
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  act(() => { set.call(from, "2025-12-31"); from.dispatchEvent(new Event("input", { bubbles: true })); });
  expect(setFrom).toHaveBeenCalledWith("2025-12-31");
  act(() => { set.call(to, "2026-01-05"); to.dispatchEvent(new Event("input", { bubbles: true })); });
  expect(setTo).toHaveBeenCalledWith("2026-01-05");
});

it("highlights the active preset and applies a clicked one", () => {
  const { setFrom, setTo } = render();
  const [p7, p30] = [...host!.querySelectorAll("button")] as HTMLButtonElement[];
  expect(p7.className).toContain("key");
  expect(p30.className).not.toContain("key");
  expect(p30.disabled).toBe(true);
  expect(p30.title).toBe("Upgrade");
  act(() => p7.click());
  expect(setFrom).toHaveBeenCalledWith("2026-01-01");
  expect(setTo).toHaveBeenCalledWith("2026-01-07");
  expect((host!.querySelectorAll("input")[1] as HTMLInputElement).max).toBe(todayUTC());
});

it("computes UTC days", () => {
  expect(daysAgoUTC(0)).toBe(todayUTC());
  expect(Date.parse(todayUTC()) - Date.parse(daysAgoUTC(3))).toBe(3 * 86_400_000);
});
