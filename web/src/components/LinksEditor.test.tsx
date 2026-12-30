// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import type { LinkRow } from "../lib/pageLists";
import { LinksEditor } from "./LinksEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

function render(rows: LinkRow[], openItem: number | null = null, lang?: string) {
  const h = { setOpenItem: vi.fn(), onField: vi.fn(), onOp: vi.fn(), onHighlight: vi.fn() };
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<LinksEditor rows={rows} lang={lang} openItem={openItem} {...h} />));
  return h;
}
const row = (slot: number, label: string, url = `https://${slot}.example`, extra = {}): LinkRow => ({ slot, label, url, ...extra });
function setValue(el: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event("input", { bubbles: true })); });
}
const add = () => [...host!.querySelectorAll("button")].find((b) => b.textContent === "+ Add link");

it("addresses ops by slot while bounding them by position", () => {
  const h = render([row(1, "Shop"), row(3, "")]);
  expect([...host!.querySelectorAll(".pitem-sum")].map((s) => s.textContent)).toEqual(["Shop", "https://3.example"]);
  const up = host!.querySelectorAll("button[aria-label='Move up']") as NodeListOf<HTMLButtonElement>;
  expect(up[0].disabled).toBe(true);
  expect(up[1].disabled).toBe(false);
  act(() => up[1].click());
  expect(h.onOp).toHaveBeenCalledWith("up", 3);
  act(() => add()!.click());
  expect(h.onOp).toHaveBeenLastCalledWith("add", 2);
});

it("stops adding and duplicating at five links", () => {
  render([0, 1, 2, 3, 4].map((s) => row(s, `L${s}`)));
  expect(add()).toBeUndefined();
  expect((host!.querySelector("button[aria-label='Duplicate']") as HTMLButtonElement).disabled).toBe(true);
});

it("edits text and URL of the open slot and highlights them", () => {
  const h = render([row(2, "Shop")], 2);
  const text = host!.querySelector("input[aria-label='Button text']") as HTMLInputElement;
  const url = host!.querySelector("input[aria-label='Destination URL']") as HTMLInputElement;
  setValue(text, "Store");
  setValue(url, "https://store.example");
  expect(h.onField.mock.calls).toEqual([[2, "label", "Store"], [2, "url", "https://store.example"]]);
  act(() => { text.dispatchEvent(new FocusEvent("focusin", { bubbles: true })); });
  expect(h.onHighlight).toHaveBeenLastCalledWith({ list: "links", index: 2, field: "label" });
  act(() => (host!.querySelector(".pitem-toggle") as HTMLButtonElement).click());
  expect(h.setOpenItem).toHaveBeenCalledWith(null);
});

it("translates only the texts", () => {
  const h = render([row(0, "Shop", "https://s", { "label@he": "חנות" })], 0, "he");
  expect(host!.querySelector("input[aria-label='Destination URL']")).toBeNull();
  expect(host!.querySelector(".pitem-ops")).toBeNull();
  expect(add()).toBeUndefined();
  const text = host!.querySelector("input[aria-label='Button text']") as HTMLInputElement;
  expect(text.value).toBe("חנות");
  expect(text.placeholder).toBe("Shop");
  setValue(text, "החנות");
  expect(h.onField).toHaveBeenCalledWith(0, "label@he", "החנות");
});

it("shows an empty state", () => {
  render([]);
  expect(host!.textContent).toContain("Nothing yet");
});
