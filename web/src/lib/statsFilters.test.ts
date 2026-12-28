import { describe, expect, it } from "vitest";
import { decodeFilters, encodeFilters, filterCount, filtersFromSearch, filtersKey, hasFilter, toggleFilter, withFilters } from "./statsFilters";

describe("statsFilters", () => {
  it("round-trips through the URL, keeping other parameters", () => {
    const f = { country: ["DE", "FR"], device: ["mobile"], utm_campaign: ["spring:sale"] };
    const q = withFilters(new URLSearchParams("tab=links&f=os:ios"), f);
    expect(q.get("tab")).toBe("links");
    expect(q.getAll("f")).toEqual(["utm_campaign:spring:sale", "country:DE", "country:FR", "device:mobile"]);
    expect(filtersFromSearch(new URLSearchParams(q.toString()))).toEqual(f);
    expect(filtersFromSearch(withFilters(q, {}))).toEqual({});
  });

  it("encodes in a stable order", () => {
    expect(encodeFilters({ device: ["mobile"], referrer: ["x.com"] })).toEqual(["referrer:x.com", "device:mobile"]);
    expect(filtersKey({ device: ["mobile"], referrer: ["x.com"] })).toBe(filtersKey({ referrer: ["x.com"], device: ["mobile"] }));
  });

  it("drops what the server would refuse", () => {
    expect(decodeFilters(["password:x", "country", ":DE", "country:", "os:ios", "os:ios", "ref:" + "x".repeat(101)])).toEqual({ os: ["ios"] });
    const many = Array.from({ length: 30 }, (_, i) => `ref:v${i}`);
    expect(filterCount(decodeFilters(many))).toBe(20);
  });

  it("toggles values (OR within a dimension)", () => {
    let f = toggleFilter({}, "country", "DE");
    f = toggleFilter(f, "country", "FR");
    expect(f).toEqual({ country: ["DE", "FR"] });
    expect(hasFilter(f, "country", "FR")).toBe(true);
    f = toggleFilter(f, "country", "DE");
    f = toggleFilter(f, "country", "FR");
    expect(f).toEqual({});
  });
});
