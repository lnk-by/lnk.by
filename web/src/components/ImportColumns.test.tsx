// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it } from "vitest";
import { localZone } from "../lib/period";
import { ImportColumns } from "./ImportColumns";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render() {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<ImportColumns />));
}
const chip = (name: string) => [...host!.querySelectorAll("button.col-chip")].find((b) => b.textContent!.replace(" *", "") === name) as HTMLButtonElement;
const tip = () => host!.querySelector(".col-tip");

it("lists the columns in template order, marking the required one", () => {
  render();
  expect([...host!.querySelectorAll("button.col-chip")].map((b) => b.textContent)).toEqual(
    ["target *", "key", "campaign", "validFrom", "validUntil", "totalLimit", "dailyLimit", "hourlyLimit"]);
  expect(tip()).toBeNull();
});

it("opens a column's card on click and closes it on a second click", () => {
  render();
  act(() => chip("target").click());
  expect(tip()!.textContent).toContain("required");
  expect(tip()!.textContent).toContain("Also recognized as: url, destination, long url, link");
  expect(chip("target").getAttribute("aria-expanded")).toBe("true");
  act(() => chip("target").click());
  expect(tip()).toBeNull();
});

it("lists date formats with the bound's meaning and the browser zone", () => {
  render();
  act(() => chip("validUntil").click());
  expect(tip()!.querySelectorAll(".col-formats tbody tr")).toHaveLength(5);
  expect(tip()!.textContent).toContain("A date alone means through the end of that day.");
  expect(tip()!.textContent).toContain(`(${localZone()})`);
  act(() => chip("validFrom").click());
  expect(tip()!.textContent).toContain("A date alone means from the start of that day.");
});

it("opens on hover and focus, closes on leave and blur; no alias line when there are none", () => {
  render();
  act(() => { chip("dailyLimit").dispatchEvent(new MouseEvent("mouseover", { bubbles: true })); });
  expect(tip()!.textContent).toContain("per day");
  expect(tip()!.querySelector(".col-aliases")).toBeNull();
  act(() => { host!.querySelector(".import-cols")!.dispatchEvent(new MouseEvent("mouseout", { bubbles: true, relatedTarget: document.body })); });
  expect(tip()).toBeNull();
  act(() => chip("key").focus());
  expect(tip()!.textContent).toContain("spring-sale");
  act(() => chip("key").blur());
  expect(tip()).toBeNull();
});
