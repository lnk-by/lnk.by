// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it } from "vitest";
import { emptySchedule, type Schedule } from "../lib/schedule";
import { ScheduleEditor } from "./ScheduleEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

// Renders the editor over parent state; current() is the latest schedule.
function render(initial: Schedule = { ...emptySchedule("UTC") }) {
  let latest = initial;
  function Wrap() {
    const [s, setS] = useState(initial);
    latest = s;
    return <ScheduleEditor schedule={s} onChange={setS} />;
  }
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<Wrap />));
  return { current: () => latest };
}

const days = () => [...host!.querySelectorAll("button.sched-day")] as HTMLButtonElement[];
const checkboxes = () => [...host!.querySelectorAll("input[type=checkbox]")] as HTMLInputElement[];
const preview = () => host!.querySelector(".sched-preview")!.textContent;
const click = (el: Element, shiftKey = false) => act(() => { el.dispatchEvent(new MouseEvent("click", { bubbles: true, shiftKey })); });
function setValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}

it("starts as always and toggles single days", () => {
  const { current } = render();
  expect(preview()).toContain("always (no limits set)");
  expect(host!.textContent).toContain("any day");
  click(days()[3]);
  click(days()[1]);
  expect(current().days).toEqual([1, 3]);
  expect(days()[1].className).toContain("on");
  click(days()[3]);
  expect(current().days).toEqual([1]);
  expect(preview()).toContain('now.getDayOfWeek("UTC") in [1]');
});

it("selects a run with shift-click from the last clicked day, either direction", () => {
  const { current } = render();
  click(days()[5]);
  click(days()[1], true);
  expect(current().days).toEqual([1, 2, 3, 4, 5]);
  click(days()[0], true); // anchor is now 1
  expect(current().days).toEqual([0, 1, 2, 3, 4, 5]);
});

it("switches between a fixed zone and the visitor's zone", () => {
  const { current } = render();
  const zone = host!.querySelector("select")!;
  setValue(zone, "visitor");
  expect(current()).toMatchObject({ visitorZone: true, zone: "UTC" });
  setValue(zone, "Asia/Tokyo");
  expect(current()).toMatchObject({ visitorZone: false, zone: "Asia/Tokyo" });
});

it("adds a time window, notes when it crosses midnight, and removes it", () => {
  const { current } = render();
  click(checkboxes()[0]);
  expect(current().time).toEqual({ from: "09:00", to: "17:00" });
  const [from, to] = [...host!.querySelectorAll("input[type=time]")] as HTMLInputElement[];
  setValue(from, "22:00");
  setValue(to, "06:00");
  expect(current().time).toEqual({ from: "22:00", to: "06:00" });
  expect(host!.textContent).toContain("crosses midnight");
  expect(preview()).toContain(">= 1320 ||");
  click(checkboxes()[0]);
  expect(current().time).toBeNull();
});

it("edits a month range that wraps over New Year", () => {
  const { current } = render();
  click(checkboxes()[1]);
  expect(current().months).toEqual({ from: 1, to: 12 });
  const [from, to] = [...host!.querySelectorAll(".sched-range select")] as HTMLSelectElement[];
  setValue(from, "11");
  setValue(to, "2");
  expect(current().months).toEqual({ from: 11, to: 2 });
  expect(host!.textContent).toContain("wraps over New Year");
});

it("adds a date window ending far in the future, and edits it", () => {
  const { current } = render();
  click(checkboxes()[2]);
  expect(current().dates).toEqual({ from: new Date().toISOString().slice(0, 10), to: "2050-01-01" });
  const [from, to] = [...host!.querySelectorAll("input[type=date]")] as HTMLInputElement[];
  setValue(from, "2026-01-10");
  setValue(to, "2026-01-20");
  expect(current().dates).toEqual({ from: "2026-01-10", to: "2026-01-20" });
  expect(preview()).toContain('timestamp("2026-01-21T00:00:00+00:00")');
});
