// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import type { TemplateField } from "../api/types";
import type { Item } from "../lib/pageLists";
import { ListEditor, PanelSection } from "./ListEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

const fields: TemplateField[] = [
  { key: "name", label: "Name", type: "text" },
  { key: "price", label: "Price / note", type: "text" },
  { key: "img", label: "Picture", type: "image" },
];

function render(p: { items: Item[]; lang?: string; openItem?: number | null; renderField?: (f: TemplateField, i: number) => JSX.Element | undefined }) {
  const h = { setOpenItem: vi.fn(), onField: vi.fn(), onOp: vi.fn(), onHighlight: vi.fn() };
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(
    <ListEditor list="items" fields={fields} items={p.items} lang={p.lang} openItem={p.openItem ?? null} {...h}
      addLabel="+ Add dish" summary={(it, lang) => String((lang && it[`name@${lang}`]) || it.name || "")} renderField={p.renderField} />,
  ));
  return h;
}
const btn = (label: string, i = 0) => host!.querySelectorAll(`button[aria-label='${label}']`)[i] as HTMLButtonElement;
function setValue(el: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event("input", { bubbles: true })); });
}

it("lists items with summaries, an empty marker and bounded ops", () => {
  const h = render({ items: [{ name: "Soup" }, {}] });
  const sums = [...host!.querySelectorAll(".pitem-sum")].map((s) => s.textContent);
  expect(sums).toEqual(["Soup", "(empty)"]);
  expect(btn("Move up", 0).disabled).toBe(true);
  expect(btn("Move down", 1).disabled).toBe(true);
  act(() => btn("Move down", 0).click());
  expect(h.onOp).toHaveBeenCalledWith("down", 0);
  act(() => btn("Duplicate", 1).click());
  act(() => btn("Remove", 1).click());
  expect(h.onOp.mock.calls.slice(1)).toEqual([["dup", 1], ["remove", 1]]);
  act(() => [...host!.querySelectorAll("button")].find((b) => b.textContent === "+ Add dish")!.click());
  expect(h.onOp).toHaveBeenLastCalledWith("add", 2);
});

it("shows the empty state", () => {
  render({ items: [] });
  expect(host!.textContent).toContain("Nothing yet");
});

it("toggles an item and highlights it in the preview", () => {
  const h = render({ items: [{ name: "Soup" }], openItem: null });
  act(() => (host!.querySelector(".pitem-toggle") as HTMLButtonElement).click());
  expect(h.setOpenItem).toHaveBeenCalledWith(0);
  expect(h.onHighlight).toHaveBeenCalledWith({ list: "items", index: 0 });
});

it("edits an open item's fields, with a custom renderer for some", () => {
  const h = render({ items: [{ name: "Soup", price: "5" }], openItem: 0, renderField: (f) => (f.key === "img" ? <i className="custom">pic</i> : undefined) });
  expect(host!.querySelector(".custom")).not.toBeNull();
  const inputs = [...host!.querySelectorAll(".pitem-body input")] as HTMLInputElement[];
  expect(inputs.map((i) => i.value)).toEqual(["Soup", "5"]);
  setValue(inputs[1], "7");
  expect(h.onField).toHaveBeenCalledWith(0, "price", "7");
  act(() => { inputs[0].dispatchEvent(new FocusEvent("focusin", { bubbles: true })); });
  expect(h.onHighlight).toHaveBeenCalledWith({ list: "items", index: 0, field: "name" });
});

it("translates only text fields, into name@lang, with the default text as placeholder and no ops", () => {
  const h = render({ items: [{ name: "Soup", "name@he": "מרק", price: "5" }], lang: "he", openItem: 0 });
  expect(host!.querySelector(".pitem-ops")).toBeNull();
  expect(host!.textContent).not.toContain("+ Add dish");
  expect(host!.querySelector(".pitem-sum")!.textContent).toBe("מרק");
  const inputs = [...host!.querySelectorAll(".pitem-body input")] as HTMLInputElement[];
  expect(inputs).toHaveLength(2); // the image isn't translated
  expect(inputs[0].value).toBe("מרק");
  expect(inputs[1].placeholder).toBe("5");
  setValue(inputs[1], "5 ₪");
  expect(h.onField).toHaveBeenCalledWith(0, "price@he", "5 ₪");
});

function drag(type: string, el: Element, clientY = 0) {
  const e = new MouseEvent(type, { bubbles: true, cancelable: true, clientY });
  Object.defineProperty(e, "dataTransfer", { value: { setData() {}, setDragImage() {}, effectAllowed: "", dropEffect: "" } });
  act(() => { el.dispatchEvent(e); });
  return e;
}

it("moves an item by drag and drop", () => {
  const h = render({ items: [{ name: "A" }, { name: "B" }, { name: "C" }] });
  const cards = [...host!.querySelectorAll(".pitem")];
  const grips = [...host!.querySelectorAll(".pitem-grip")];
  drag("dragstart", grips[0]);
  expect(cards[0].className).toContain("dragging");
  const over = drag("dragover", cards[2], 10); // rect is all zeros, so any positive y is the lower half
  expect(over.defaultPrevented).toBe(true);
  expect(cards[2].className).toContain("drop-after");
  drag("drop", cards[2], 10);
  expect(h.onOp).toHaveBeenCalledWith("move", 0, 2);
  drag("dragend", grips[0]);
  expect(cards[0].className).not.toContain("dragging");
  // a card doesn't accept a drop on itself, nor anything with no drag going on
  expect(drag("dragover", cards[1]).defaultPrevented).toBe(false);
});

it("PanelSection toggles and shows the count", () => {
  const onToggle = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<><PanelSection id="a" title="Dishes" count={3} open onToggle={onToggle}><p>body</p></PanelSection><PanelSection id="b" title="X" count={0} open={false} onToggle={onToggle}><p>hidden</p></PanelSection></>));
  expect([...host.querySelectorAll(".psec-count")].map((c) => c.textContent)).toEqual(["3", "none"]);
  expect(host.textContent).toContain("body");
  expect(host.textContent).not.toContain("hidden");
  act(() => (host!.querySelector(".psec-head") as HTMLButtonElement).click());
  expect(onToggle).toHaveBeenCalled();
});
