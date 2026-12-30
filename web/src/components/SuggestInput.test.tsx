// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { SuggestInput } from "./SuggestInput";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

const SUGG = ["social", "paid_social", "email", "sms"];

function render(onChange = vi.fn(), initial = "", disabled = false) {
  function Wrap() {
    const [v, setV] = useState(initial);
    return <SuggestInput value={v} disabled={disabled} suggestions={SUGG} onChange={(x) => { onChange(x); setV(x); }} />;
  }
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<Wrap />));
  return { input: host.querySelector("input")!, onChange };
}

const options = () => [...host!.querySelectorAll("li[role=option]")].map((li) => li.textContent);
const active = () => host!.querySelector("li.active")?.textContent ?? null;
function type(input: HTMLInputElement, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  act(() => { set.call(input, value); input.dispatchEvent(new Event("input", { bubbles: true })); });
}
const key = (input: HTMLInputElement, k: string, extra: KeyboardEventInit = {}) =>
  act(() => { input.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...extra })); });
const mouseDown = (el: Element) => act(() => { el.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true })); });

it("shows matches while typing, prefix hits first", () => {
  const { input, onChange } = render();
  expect(options()).toEqual([]);
  type(input, "so");
  expect(onChange).toHaveBeenLastCalledWith("so");
  expect(options()).toEqual(["social", "paid_social"]);
  expect(input.getAttribute("aria-expanded")).toBe("true");
});

it("opens every suggestion on ArrowDown and Ctrl+Space, and moves with the arrows", () => {
  const { input } = render();
  key(input, "ArrowDown");
  expect(options()).toEqual(SUGG);
  expect(active()).toBe("social");
  key(input, "ArrowDown");
  expect(active()).toBe("paid_social");
  key(input, "ArrowUp");
  key(input, "ArrowUp");
  expect(active()).toBe("sms"); // wraps
  key(input, "Escape");
  expect(options()).toEqual([]);
  key(input, " ", { ctrlKey: true });
  expect(options()).toEqual(SUGG);
  key(input, "Tab");
  expect(options()).toEqual([]);
});

it("picks with Enter or a mouse press and closes", () => {
  const { input, onChange } = render();
  key(input, "ArrowDown");
  key(input, "ArrowDown");
  key(input, "Enter");
  expect(onChange).toHaveBeenLastCalledWith("paid_social");
  expect(options()).toEqual([]);
  mouseDown(input); // a click opens all
  expect(options()).toEqual(SUGG);
  mouseDown(host!.querySelectorAll("li")[2]);
  expect(onChange).toHaveBeenLastCalledWith("email");
  expect(input.value).toBe("email");
});

it("starts the highlight at the current value and toggles on repeated clicks", () => {
  const { input } = render(vi.fn(), "email");
  mouseDown(input);
  expect(active()).toBe("email");
  mouseDown(input);
  expect(options()).toEqual([]);
});

it("stays closed when disabled", () => {
  const { input } = render(vi.fn(), "", true);
  key(input, "ArrowDown");
  expect(options()).toEqual([]);
});
