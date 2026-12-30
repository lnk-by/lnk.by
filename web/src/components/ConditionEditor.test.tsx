// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, expect, it } from "vitest";
import { ConditionEditor } from "./ConditionEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

beforeAll(() => {
  Element.prototype.scrollIntoView ??= function () {};
});

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(initial: string) {
  let latest = initial;
  function Wrap() {
    const [v, setV] = useState(initial);
    latest = v;
    return <ConditionEditor value={v} onChange={setV} />;
  }
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<Wrap />));
  return { cel: () => latest };
}

const button = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
const rows = () => [...host!.querySelectorAll(".cond-row")];
function setValue(el: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) {
  const proto = Object.getPrototypeOf(el);
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}
const key = (el: Element, k: string, init: KeyboardEventInit = {}) =>
  act(() => { el.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...init })); });
const flush = () => act(() => new Promise((r) => setTimeout(r, 30)));

it("parses a simple AND into rules and edits them back to CEL", () => {
  const { cel } = render('os == "ios" && country == "DE"');
  expect(rows()).toHaveLength(2);
  const [osRow, countryRow] = rows();
  expect((osRow.querySelectorAll("select")[1] as HTMLSelectElement).value).toBe("ios");
  setValue(osRow.querySelectorAll("select")[1] as HTMLSelectElement, "android");
  expect(cel()).toBe('os == "android" && country == "DE"');
  setValue(countryRow.querySelector("input")!, "fr");
  expect(cel()).toBe('os == "android" && country == "FR"'); // country is upper-cased
});

it("adds, retargets and removes rules; empty values are left out", () => {
  const { cel } = render("");
  expect(host!.textContent).toContain("Any visitor");
  act(() => button("+ rule").click());
  expect(rows()).toHaveLength(1);
  expect(cel()).toBe("");
  const fieldSel = rows()[0].querySelector("select")!;
  setValue(fieldSel, "lang");
  setValue(rows()[0].querySelector("input")!, " de ");
  expect(cel()).toBe('lang == "de"');
  act(() => button("+ rule").click());
  setValue(rows()[1].querySelectorAll("select")[1] as HTMLSelectElement, "ios");
  expect(cel()).toBe('lang == "de" && os == "ios"');
  act(() => (rows()[0].querySelector("button[aria-label='Remove rule']") as HTMLButtonElement).click());
  expect(cel()).toBe('os == "ios"');
});

it("opens anything but a plain AND in the CEL editor, and goes back only when it parses", () => {
  const { cel } = render('os == "ios" || hour < 9');
  const ta = host!.querySelector("textarea")!;
  expect(ta.value).toBe('os == "ios" || hour < 9');
  act(() => button("← simple rules").click());
  expect(host!.querySelector("textarea")).not.toBeNull(); // still advanced
  setValue(ta, 'device == "mobile"');
  expect(cel()).toBe('device == "mobile"');
  act(() => button("← simple rules").click());
  expect(host!.querySelector("textarea")).toBeNull();
  expect(rows()).toHaveLength(1);
  act(() => button("advanced (CEL)").click());
  expect(host!.querySelector("textarea")).not.toBeNull();
});

function menuAt(text: string) {
  const r = render("os == 1 || x"); // advanced
  const ta = host!.querySelector("textarea")!;
  setValue(ta, text);
  ta.setSelectionRange(text.length, text.length);
  key(ta, " ", { ctrlKey: true });
  const head = host!.querySelector(".cel-suggest-head")?.textContent;
  const items = [...host!.querySelectorAll(".cel-suggest-item code")].map((c) => c.textContent);
  return { ...r, ta, head, items };
}

it("suggests fields, then operators, then values on Ctrl+Space", () => {
  let m = menuAt("dev");
  expect(m.head).toBe("fields");
  expect(m.items).toEqual(["device"]);
  act(() => root!.unmount()); host!.remove();

  m = menuAt("hour ");
  expect(m.head).toBe("hour operators");
  expect(m.items).toContain(">=");
  act(() => root!.unmount()); host!.remove();

  m = menuAt("langs ");
  expect(m.items).toEqual([".exists(…)", ".all(…)"]);
  act(() => root!.unmount()); host!.remove();

  m = menuAt('os == "an');
  expect(m.head).toBe("os values");
  expect(m.items).toEqual(["android"]);
  act(() => root!.unmount()); host!.remove();

  m = menuAt('country in ["DE", ');
  expect(m.items).toContain("US");
  act(() => root!.unmount()); host!.remove();

  m = menuAt('now.getHours("Asia/Tok');
  expect(m.head).toBe("time zones");
  expect(m.items).toEqual(["Asia/Tokyo"]);
});

it("inserts the highlighted suggestion with Enter, replacing what was typed", async () => {
  const m = menuAt('os == "an');
  key(m.ta, "Enter");
  expect(m.cel()).toBe('os == "android"');
  expect(host!.querySelector(".cel-suggest")).toBeNull();
  await flush();
});

it("moves through the menu with the arrows and picks with the mouse", async () => {
  const m = menuAt("country ");
  key(m.ta, "ArrowDown");
  key(m.ta, "ArrowDown");
  key(m.ta, "ArrowDown"); // clamps at the last
  key(m.ta, "ArrowUp");
  expect(host!.querySelector(".cel-suggest-item.active code")!.textContent).toBe("!=");
  key(m.ta, "Tab");
  expect(m.cel()).toBe("country != ");
  await flush();
  // the `in` operator leaves the caret inside the brackets
  m.ta.setSelectionRange(8, 8);
  setValue(m.ta, "country ");
  m.ta.setSelectionRange(8, 8);
  key(m.ta, " ", { ctrlKey: true });
  const inItem = [...host!.querySelectorAll(".cel-suggest-item")].find((b) => b.querySelector("code")!.textContent === "in")!;
  act(() => { inItem.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true })); });
  expect(m.cel()).toBe("country in []");
  await flush();
  expect(m.ta.selectionStart).toBe(12);
});

it("closes the menu on Escape and on a second Ctrl+Space", () => {
  const m = menuAt("o");
  expect(m.items).toContain("os");
  key(m.ta, "Escape");
  expect(host!.querySelector(".cel-suggest")).toBeNull();
  key(m.ta, " ", { ctrlKey: true });
  expect(host!.querySelector(".cel-suggest")).not.toBeNull();
  key(m.ta, " ", { ctrlKey: true });
  expect(host!.querySelector(".cel-suggest")).toBeNull();
});
