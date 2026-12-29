import { describe, expect, it } from "vitest";
import type { PageConfig } from "../api/types";
import {
  addCategory, addGroup, catsView, deleteCategory, deleteGroup, groupsOf, itemCats, moveGroup, nameIn, newId, renameCat, setItemCat, usage,
} from "./menuCats";

const menu = (): PageConfig => ({
  categoryGroups: [
    { id: "g1", name: "Diet", "name@he": "תזונה", categories: [{ id: "veg", name: "Vegan" }, { id: "gf", name: "Gluten-free", "name@he": " " }] },
    { id: "g2", name: "Course", categories: [{ id: "main", name: "Main" }] },
  ],
  items: [{ name: "Soup", categories: ["veg", "main"] }, { name: "Bread", categories: ["gf", "", 3] }, { name: "Water" }],
});

describe("reading", () => {
  it("normalizes groups and item categories", () => {
    expect(groupsOf({})).toEqual([]);
    expect(groupsOf({ categoryGroups: [null, { id: "x", name: "X" }] })).toEqual([{ id: "x", name: "X", categories: [] }]);
    expect(itemCats(undefined)).toEqual([]);
    expect(itemCats({ categories: ["a", "", 1, "b"] })).toEqual(["a", "b"]);
  });

  it("names in a language with fallback for blank translations", () => {
    const g = groupsOf(menu())[0];
    expect(nameIn(g, "he")).toBe("תזונה");
    expect(nameIn(g)).toBe("Diet");
    expect(nameIn(g.categories[1], "he")).toBe("Gluten-free");
  });

  it("counts usage per category and per group", () => {
    const c = menu();
    expect(usage(c, "veg")).toBe(1);
    expect(usage(c, "g1")).toBe(2);
    expect(usage(c, "nope")).toBe(0);
  });

  it("views categories for the preview", () => {
    expect(catsView(menu(), "he")[0]).toEqual({ id: "g1", name: "תזונה", cats: [{ id: "veg", name: "Vegan" }, { id: "gf", name: "Gluten-free" }] });
  });

  it("makes ids unique across groups and categories", () => {
    const id = newId(menu());
    expect(id).toMatch(/^c[a-z0-9]+$/);
    expect(["g1", "g2", "veg", "gf", "main"]).not.toContain(id);
  });
});

describe("editing", () => {
  it("adds and renames groups and categories (with translations)", () => {
    const { config, id } = addGroup(menu(), "Spice");
    expect(groupsOf(config).slice(-1)[0]).toEqual({ id, name: "Spice", categories: [] });
    let c = renameCat(config, "veg", "Plant-based");
    c = renameCat(c, "g2", "Plat", "fr");
    expect(groupsOf(c)[0].categories[0].name).toBe("Plant-based");
    expect(groupsOf(c)[1]["name@fr"]).toBe("Plat");
  });

  it("adds a category and assigns it to a dish", () => {
    const { config, id } = addCategory(menu(), "g2", "Dessert", 2, "des");
    expect(id).toBe("des");
    expect(groupsOf(config)[1].categories.map((x) => x.id)).toEqual(["main", "des"]);
    expect(itemCats((config.items as Record<string, unknown>[])[2])).toEqual(["des"]);
    const { config: c2 } = addCategory(menu(), "g2", "Side");
    expect(itemCats((c2.items as Record<string, unknown>[])[2])).toEqual([]);
  });

  it("toggles a dish's category without duplicates", () => {
    let c = setItemCat(menu(), 0, "veg", true);
    expect(itemCats((c.items as Record<string, unknown>[])[0])).toEqual(["main", "veg"]);
    c = setItemCat(c, 0, "veg", false);
    expect(itemCats((c.items as Record<string, unknown>[])[0])).toEqual(["main"]);
  });

  it("deleting a category or group unassigns it from every dish", () => {
    let c = deleteCategory(menu(), "veg");
    expect(groupsOf(c)[0].categories.map((x) => x.id)).toEqual(["gf"]);
    expect(itemCats((c.items as Record<string, unknown>[])[0])).toEqual(["main"]);
    c = deleteGroup(menu(), "g1");
    expect(groupsOf(c).map((g) => g.id)).toEqual(["g2"]);
    expect((c.items as Record<string, unknown>[]).map(itemCats)).toEqual([["main"], [], []]);
    expect(deleteGroup(menu(), "none")).toEqual(menu());
  });

  it("moves a group within bounds only", () => {
    expect(groupsOf(moveGroup(menu(), "g1", 1)).map((g) => g.id)).toEqual(["g2", "g1"]);
    const same = menu();
    expect(moveGroup(same, "g1", -1)).toBe(same);
    expect(moveGroup(same, "zz", 1)).toBe(same);
  });

  it("does not mutate the input", () => {
    const c = menu();
    const before = JSON.stringify(c);
    deleteGroup(c, "g1");
    renameCat(c, "veg", "X");
    setItemCat(c, 0, "gf", true);
    expect(JSON.stringify(c)).toBe(before);
  });
});
