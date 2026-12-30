import { describe, expect, it } from "vitest";
import type { PageConfig, TemplateField } from "../api/types";
import { addLanguage, copyTexts, langKey, makeDefault, missingCount, myLanguages, pageLanguages, removeLanguage, setOnlyLanguage, translatable } from "./pageLangs";

const fields: TemplateField[] = [
  { key: "title", label: "Title", type: "text" },
  { key: "headers", label: "Headers", type: "textarea" },
  { key: "color", label: "Color", type: "color" as never },
  { key: "items", label: "Items", type: "list", item: [{ key: "name", label: "Name", type: "text" }, { key: "price", label: "Price", type: "text" }, { key: "img", label: "Image", type: "image" as never }] },
  { key: "channels", label: "Contacts", type: "channels" as never },
  { key: "categoryGroups", label: "Categories", type: "categoryGroups" as never },
];

const page = (): PageConfig => ({
  languages: ["en", "he"],
  title: "Menu",
  "title@he": "תפריט",
  headers: "X-A: 1",
  color: "#fff",
  items: [{ name: "Soup", price: "12", img: "a.png", categories: ["veg"] }, { name: "Tea", "name@he": "תה", price: "5" }],
  channels: [{ type: "phone", value: "123", label: "Call us" }],
  categoryGroups: [{ id: "g", name: "Diet", categories: [{ id: "veg", name: "Vegan" }, { id: "unused", name: "Spicy" }] }],
});

describe("languages", () => {
  it("picks the user's supported languages, mapping legacy tags", () => {
    expect(myLanguages("he", ["iw-IL", "en-US", "nb", "xx", "EN"])).toEqual(["he", "en", "no"]);
    expect(myLanguages("", ["nn-NO"])).toEqual(["no"]);
  });

  it("lists a page's languages, from the legacy single language or en", () => {
    expect(pageLanguages({ languages: ["fr", "", 3, "de"] })).toEqual(["fr", "de"]);
    expect(pageLanguages({ language: "ru" })).toEqual(["ru"]);
    expect(pageLanguages({})).toEqual(["en"]);
  });

  it("keys translations", () => {
    expect(langKey("title", "en", "en")).toBe("title");
    expect(langKey("title", "he", "en")).toBe("title@he");
    expect(translatable(fields[0])).toBe(true);
    expect(translatable(fields[1])).toBe(false); // headers are technical
    expect(translatable(fields[2])).toBe(false);
  });

  it("adds a language once and replaces a one-language page's language", () => {
    const c = addLanguage({}, "fr");
    expect(c.languages).toEqual(["en", "fr"]);
    expect(addLanguage(c, "fr")).toBe(c);
    expect(setOnlyLanguage({ language: "en", title: "x" }, "de")).toEqual({ languages: ["de"], title: "x" });
  });
});

describe("missingCount", () => {
  it("counts texts with letters lacking a translation, used categories only", () => {
    // title ok; items: Soup missing, "12"/"5" no letters, Tea ok; channel label missing; Diet + Vegan missing; Spicy unused
    expect(missingCount(page(), fields, "he")).toBe(4);
    expect(missingCount(page(), fields, "fr")).toBe(6); // title, Soup, Tea, label, Diet, Vegan
  });
});

describe("removeLanguage", () => {
  it("drops the language and every translation in it, without touching the input", () => {
    const c = page();
    (c.categoryGroups as { categories: Record<string, unknown>[] }[])[0].categories[0]["name@he"] = "טבעוני";
    (c.channels as Record<string, unknown>[])[0]["label@he"] = "התקשרו";
    const next = removeLanguage(c, fields, "he");
    expect(next.languages).toEqual(["en"]);
    expect(JSON.stringify(next)).not.toContain("@he");
    expect(c["title@he"]).toBe("תפריט");
  });
});

describe("makeDefault", () => {
  it("swaps texts between the old and the new default", () => {
    const next = makeDefault(page(), fields, "he");
    expect(next.languages).toEqual(["he", "en"]);
    expect(next.title).toBe("תפריט");
    expect(next["title@en"]).toBe("Menu");
    expect(next["title@he"]).toBeUndefined();
    const items = next.items as Record<string, unknown>[];
    expect(items[1].name).toBe("תה");
    expect(items[1]["name@en"]).toBe("Tea");
    // no translation: the old text stays the default
    expect(items[0].name).toBe("Soup");
    expect(items[0]["name@en"]).toBeUndefined();
  });

  it("is a no-op for the current default or an unknown language", () => {
    const c = page();
    expect(makeDefault(c, fields, "en")).toBe(c);
    expect(makeDefault(c, fields, "fr")).toBe(c);
  });
});

describe("copyTexts", () => {
  it("copies another page's texts as a translation, pairing items by position and categories by id", () => {
    const other: PageConfig = {
      languages: ["en", "fr"],
      title: "Carte",
      "title@fr": "La carte",
      items: [{ name: "Soupe" }, { name: "Thé", "name@fr": "Thé vert" }, { name: "Extra" }],
      channels: [{ label: "Appel" }],
      categoryGroups: [{ id: "g", name: "Régime", categories: [{ id: "veg", name: "Végétalien" }] }],
    };
    const mine = page();
    (mine.items as Record<string, unknown>[])[0]["name@fr"] = "Old";
    const r = copyTexts(mine, fields, "fr", other);
    expect(r.config["title@fr"]).toBe("La carte");
    const items = r.config.items as Record<string, unknown>[];
    expect(items[0]["name@fr"]).toBe("Soupe");
    expect(items[1]["name@fr"]).toBe("Thé vert");
    expect(items[0].img).toBe("a.png");
    expect(r.unmatched).toBe(1);
    expect(r.replaced).toBe(1);
    expect(r.copied).toBe(6); // title, 2 items, channel label, group, category
    expect((r.config.channels as Record<string, unknown>[])[0]["label@fr"]).toBe("Appel");
    expect((mine.items as Record<string, unknown>[])[0]["name@fr"]).toBe("Old");
  });

  it("uses the other page's default texts when that is the language", () => {
    const r = copyTexts(page(), fields, "fr", { languages: ["fr"], title: "Carte", "title@fr": "ignored" });
    expect(r.config["title@fr"]).toBe("Carte");
    expect(r.copied).toBe(1);
  });
});
