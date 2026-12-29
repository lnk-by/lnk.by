import { beforeEach, describe, expect, it } from "vitest";
import { anonStore } from "./anonStore";

beforeEach(() => localStorage.clear());

describe("anonStore", () => {
  it("keeps the newest first, at most 50", () => {
    for (let i = 0; i < 55; i++) anonStore.add({ key: `k${i}`, target: "https://a.example", createdAt: i });
    const all = anonStore.list();
    expect(all).toHaveLength(50);
    expect(all[0].key).toBe("k54");
    expect(all[49].key).toBe("k5");
  });
  it("removes one and clears all", () => {
    anonStore.add({ key: "a", target: "t", createdAt: 1 });
    anonStore.add({ key: "b", target: "t", createdAt: 2 });
    anonStore.remove("a");
    expect(anonStore.list().map((l) => l.key)).toEqual(["b"]);
    anonStore.clear();
    expect(anonStore.list()).toEqual([]);
  });
  it("survives corrupt storage", () => {
    localStorage.setItem("lnkby.anonLinks", "{not json");
    expect(anonStore.list()).toEqual([]);
  });
});
