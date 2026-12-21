import { describe, expect, it } from "vitest";
import { applyListOp, hasContent, linkRows, setItemField } from "./pageLists";

describe("applyListOp on an array list", () => {
  const cfg = { title: "x", items: [{ n: "a" }, { n: "b" }, { n: "c" }] };
  const names = (c: Record<string, unknown>) => (c.items as { n: string }[]).map((i) => i.n).join("");

  it("moves to a position (drag and drop), both ways", () => {
    expect(names(applyListOp(cfg, "items", "move", 0, {}, 2).config)).toBe("bca");
    const r = applyListOp(cfg, "items", "move", 2, {}, 0);
    expect(names(r.config)).toBe("cab");
    expect(r.focus).toBe(0);
  });

  it("clamps a move past the end and ignores a move to the same place or to -1", () => {
    expect(names(applyListOp(cfg, "items", "move", 0, {}, 9).config)).toBe("bca");
    expect(applyListOp(cfg, "items", "move", 1, {}, 1).config).toBe(cfg);
    expect(applyListOp(cfg, "items", "move", 1, {}, -1).config).toBe(cfg);
  });

  it("up/down swap neighbours and stop at the ends", () => {
    expect(names(applyListOp(cfg, "items", "up", 1).config)).toBe("bac");
    expect(names(applyListOp(cfg, "items", "down", 1).config)).toBe("acb");
    expect(applyListOp(cfg, "items", "up", 0).config).toBe(cfg);
    expect(applyListOp(cfg, "items", "down", 2).config).toBe(cfg);
  });

  it("removes and focuses the next item (or the new last)", () => {
    expect(applyListOp(cfg, "items", "remove", 1)).toEqual({ config: { ...cfg, items: [{ n: "a" }, { n: "c" }] }, focus: 1 });
    expect(applyListOp(cfg, "items", "remove", 2).focus).toBe(1);
  });

  it("duplicates as a deep copy and adds at the end", () => {
    const r = applyListOp(cfg, "items", "dup", 0);
    expect(names(r.config)).toBe("aabc");
    const items = r.config.items as object[];
    expect(items[1]).not.toBe(items[0]);
    expect(applyListOp(cfg, "items", "add", -1, { n: "z" })).toEqual({ config: { ...cfg, items: [...cfg.items, { n: "z" }] }, focus: 3 });
  });

  it("does not mutate the input", () => {
    const before = JSON.stringify(cfg);
    applyListOp(cfg, "items", "move", 0, {}, 2);
    applyListOp(cfg, "items", "remove", 0);
    expect(JSON.stringify(cfg)).toBe(before);
  });
});

describe("link-in-bio slots", () => {
  // slot 1 (link2) is empty: used slots are 0, 2, 3
  const cfg = {
    link1Label: "A", link1Url: "https://a", "link1Label@he": "א",
    link2Label: "", link2Url: "",
    link3Label: "C", link3Url: "https://c",
    link4Label: "", link4Url: "https://d",
  };

  it("lists the used slots with their translations", () => {
    expect(linkRows(cfg)).toEqual([
      { slot: 0, label: "A", url: "https://a", "label@he": "א" },
      { slot: 2, label: "C", url: "https://c" },
      { slot: 3, label: "", url: "https://d" },
    ]);
  });

  it("moves by slot, compacts the rows and carries translations along", () => {
    const r = applyListOp(cfg, "links", "move", 0, {}, 2); // slot 0 → last position
    expect(r.focus).toBe(2);
    expect(r.config).toMatchObject({
      link1Label: "C", link1Url: "https://c",
      link2Label: "", link2Url: "https://d",
      link3Label: "A", link3Url: "https://a", "link3Label@he": "א",
      link4Label: "", link4Url: "", link5Label: "", link5Url: "",
    });
    expect(r.config).not.toHaveProperty("link1Label@he");
  });

  it("removes by slot", () => {
    const r = applyListOp(cfg, "links", "remove", 2);
    expect(linkRows(r.config).map((x) => x.url)).toEqual(["https://a", "https://d"]);
  });

  it("refuses to grow past 5 buttons", () => {
    const full: Record<string, string> = {};
    for (let i = 1; i <= 5; i++) full[`link${i}Label`] = `L${i}`;
    expect(applyListOp(full, "links", "add", -1, { label: "x" }).config).toBe(full);
    expect(applyListOp(full, "links", "dup", 0).config).toBe(full);
  });

  it("setItemField writes the slot's key, or its translation", () => {
    expect(setItemField(cfg, "links", 2, "url", "u")).toMatchObject({ link3Url: "u" });
    expect(setItemField(cfg, "links", 2, "label@ru", "р")).toMatchObject({ "link3Label@ru": "р" });
  });
});

describe("hasContent", () => {
  it("ignores bookkeeping keys and blank values", () => {
    expect(hasContent(undefined)).toBe(false);
    expect(hasContent({ slot: 1, type: "text", enabled: true, actions: ["x"], label: "  " })).toBe(false);
    expect(hasContent({ label: "x" })).toBe(true);
    expect(hasContent({ options: ["a"] })).toBe(true);
  });
});
