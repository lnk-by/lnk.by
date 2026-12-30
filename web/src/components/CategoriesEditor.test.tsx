// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it } from "vitest";
import type { PageConfig } from "../api/types";
import { groupsOf, itemCats } from "../lib/menuCats";
import { CategoriesEditor, CategoryPicker } from "./CategoriesEditor";
import { ConfirmProvider } from "./Confirm";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

const menu = (): PageConfig => ({
  categoryGroups: [
    { id: "g1", name: "Diet", categories: [{ id: "veg", name: "Vegan" }, { id: "gf", name: "Gluten-free" }] },
    { id: "g2", name: "Course", categories: [{ id: "main", name: "Main" }] },
  ],
  items: [{ name: "Soup", categories: ["veg", "main"] }, { name: "Bread", categories: ["veg"] }],
});

function render(initial: PageConfig, opts: { lang?: string; suggested?: unknown; picker?: boolean } = {}) {
  let latest = initial;
  function Wrap() {
    const [c, setC] = useState(initial);
    latest = c;
    return opts.picker
      ? <CategoryPicker config={c} index={0} onChange={setC} />
      : <CategoriesEditor config={c} lang={opts.lang} suggested={opts.suggested} onChange={setC} />;
  }
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(<ConfirmProvider><Wrap /></ConfirmProvider>));
  return { config: () => latest };
}
function setValue(el: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event("input", { bubbles: true })); });
}
const enter = (el: HTMLInputElement) => act(() => { el.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })); });
const byLabel = (label: string, i = 0) => host!.querySelectorAll(`[aria-label='${label}']`)[i] as HTMLInputElement & HTMLButtonElement;
const button = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === text)!;

it("shows groups with usage counts and renames in place", () => {
  const { config } = render(menu());
  expect([...host!.querySelectorAll(".cat-count")].map((c) => c.textContent)).toEqual(["2", "0", "1"]);
  setValue(byLabel("Category name"), "Plant-based");
  expect(groupsOf(config())[0].categories[0].name).toBe("Plant-based");
  setValue(byLabel("Group name", 1), "Courses");
  expect(groupsOf(config())[1].name).toBe("Courses");
});

it("adds groups and categories on Enter, ignoring blanks", () => {
  const { config } = render(menu());
  const [addCatG1, , addGroup] = [...host!.querySelectorAll("input.cat-add")] as HTMLInputElement[];
  setValue(addCatG1, "  ");
  enter(addCatG1);
  expect(groupsOf(config())[0].categories).toHaveLength(2);
  setValue(addCatG1, " Spicy ");
  enter(addCatG1);
  expect(groupsOf(config())[0].categories.map((c) => c.name)).toEqual(["Vegan", "Gluten-free", "Spicy"]);
  expect(addCatG1.value).toBe("");
  setValue(addGroup, "Price");
  enter(addGroup);
  expect(groupsOf(config()).map((g) => g.name)).toEqual(["Diet", "Course", "Price"]);
});

it("reorders groups", () => {
  const { config } = render(menu());
  expect(byLabel("Move up", 0).disabled).toBe(true);
  act(() => byLabel("Move down", 0).click());
  expect(groupsOf(config()).map((g) => g.id)).toEqual(["g2", "g1"]);
});

it("asks before deleting a used category, and deletes only on confirm", async () => {
  const { config } = render(menu());
  act(() => byLabel("Delete category", 0).click());
  expect(document.body.textContent).toContain("Delete the category “Vegan”?");
  expect(document.body.textContent).toContain("2 dishes lose it.");
  await act(async () => button("Cancel").click());
  expect(groupsOf(config())[0].categories).toHaveLength(2);
  act(() => byLabel("Delete category", 0).click());
  await act(async () => button("Delete").click());
  expect(groupsOf(config())[0].categories.map((c) => c.id)).toEqual(["gf"]);
  expect((config().items as Record<string, unknown>[]).map(itemCats)).toEqual([["main"], []]);
});

it("deletes a whole group after confirming", async () => {
  const { config } = render(menu());
  act(() => byLabel("Delete group", 1).click());
  expect(document.body.textContent).toContain("Delete the group “Course”?");
  await act(async () => button("Delete").click());
  expect(groupsOf(config()).map((g) => g.id)).toEqual(["g1"]);
});

it("offers the suggested categories when there are none", () => {
  const suggested = [{ id: "s", name: "Diet", categories: [] }];
  const { config } = render({ items: [] }, { suggested });
  expect(host!.textContent).toContain("No categories yet.");
  act(() => button("Add the suggested categories").click());
  expect(config().categoryGroups).toEqual(suggested);
  expect(config().categoryGroups).not.toBe(suggested);
});

it("translates names only, as name@lang", () => {
  const { config } = render(menu(), { lang: "he" });
  expect(host!.querySelector("input.cat-add")).toBeNull();
  expect(byLabel("Delete group")).toBeUndefined();
  const input = byLabel("Group name");
  expect(input.placeholder).toBe("Diet");
  setValue(input, "תזונה");
  expect(groupsOf(config())[0]["name@he"]).toBe("תזונה");
  expect(groupsOf(config())[0].name).toBe("Diet");
});

it("CategoryPicker ticks a dish's categories and adds a new one to it", () => {
  const { config } = render(menu(), { picker: true });
  const toggle = host!.querySelector(".cat-picker-btn") as HTMLButtonElement;
  expect(toggle.textContent).toContain("Vegan · Main");
  act(() => toggle.click());
  const boxes = [...host!.querySelectorAll(".cat-picker-opt input")] as HTMLInputElement[];
  expect(boxes.map((b) => b.checked)).toEqual([true, false, true]);
  act(() => boxes[1].click());
  expect(itemCats((config().items as Record<string, unknown>[])[0])).toEqual(["veg", "main", "gf"]);
  const add = host!.querySelector(".cat-picker-group input.cat-add") as HTMLInputElement;
  setValue(add, "Raw");
  enter(add);
  const raw = groupsOf(config())[0].categories.find((c) => c.name === "Raw")!;
  expect(itemCats((config().items as Record<string, unknown>[])[0])).toContain(raw.id);
});

it("CategoryPicker explains where to add groups", () => {
  render({ items: [{}] }, { picker: true });
  expect(host!.textContent).toContain("No categories");
  act(() => (host!.querySelector(".cat-picker-btn") as HTMLButtonElement).click());
  expect(host!.textContent).toContain("Add category groups in the Categories section below.");
});
