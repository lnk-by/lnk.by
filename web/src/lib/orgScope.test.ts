import { describe, expect, it } from "vitest";
import { orgLabel, scopeQuery, wantsAllOrgs } from "./orgScope";

describe("scopeQuery", () => {
  it("asks for every organization only when told to", () => {
    expect(scopeQuery(true)).toBe("?scope=all");
    expect(scopeQuery(false)).toBe("");
    expect(scopeQuery()).toBe("");
  });
});

describe("wantsAllOrgs", () => {
  it("reads ?scope=all from a page URL", () => {
    expect(wantsAllOrgs("?scope=all")).toBe(true);
    expect(wantsAllOrgs("?campaign=x&scope=all")).toBe(true);
    expect(wantsAllOrgs(new URLSearchParams("scope=all"))).toBe(true);
    expect(wantsAllOrgs("")).toBe(false);
    expect(wantsAllOrgs("?scope=org")).toBe(false);
  });
});

describe("orgLabel", () => {
  const a = "11111111-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
  const b = "22222222-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
  const names = new Map([[a, "My organization"], [b, "My organization"]]);
  it("names the org and keeps same-named ones apart by a short id", () => {
    expect(orgLabel(a, names)).toEqual({ name: "My organization", short: "11111111", title: `My organization · ${a}` });
    expect(orgLabel(b, names)?.short).toBe("22222222");
  });
  it("falls back to the id for an org it can't name, and to null without an org", () => {
    expect(orgLabel("33333333-cccc", names)).toEqual({ name: "", short: "33333333", title: "33333333-cccc" });
    expect(orgLabel(null, names)).toBeNull();
    expect(orgLabel(undefined, names)).toBeNull();
  });
});
