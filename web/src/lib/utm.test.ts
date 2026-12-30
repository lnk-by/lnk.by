import { describe, expect, it } from "vitest";
import { filterSuggestions, getParam, isWebUrl, looksSigned, previewMerge, setParam, utmSuggestions } from "./utm";

describe("getParam / setParam", () => {
  it("reads a decoded value, '' when absent or valueless", () => {
    const u = "https://a.example/p?utm_source=news+letter&x=%C3%A9&flag#top";
    expect(getParam(u, "utm_source")).toBe("news letter");
    expect(getParam(u, "x")).toBe("é");
    expect(getParam(u, "flag")).toBe("");
    expect(getParam(u, "missing")).toBe("");
  });

  it("keeps a malformed escape as is", () => {
    expect(getParam("https://a.example/?k=%E0%A4%A", "k")).toBe("%E0%A4%A");
  });

  it("replaces in place, appends new keys, and keeps the fragment and other pairs byte-for-byte", () => {
    const u = "https://a.example/p?a=%20raw&utm_source=x&b=1#frag";
    expect(setParam(u, "utm_source", "g o")).toBe("https://a.example/p?a=%20raw&utm_source=g%20o&b=1#frag");
    expect(setParam(u, "utm_medium", "cpc")).toBe("https://a.example/p?a=%20raw&utm_source=x&b=1&utm_medium=cpc#frag");
  });

  it("removes a key on an empty value and drops a now-empty query", () => {
    expect(setParam("https://a.example/?utm_source=x#f", "utm_source", "")).toBe("https://a.example/#f");
    expect(setParam("https://a.example/", "utm_source", "")).toBe("https://a.example/");
  });

  it("ignores empty pairs", () => {
    expect(setParam("https://a.example/?&&a=1&", "b", "2")).toBe("https://a.example/?a=1&b=2");
  });
});

describe("isWebUrl", () => {
  it("accepts absolute http(s) only", () => {
    expect(isWebUrl("https://a.example")).toBe(true);
    expect(isWebUrl("  HTTP://a.example/x ")).toBe(true);
    expect(isWebUrl("ftp://a.example")).toBe(false);
    expect(isWebUrl("a.example/x")).toBe(false);
    expect(isWebUrl("https://")).toBe(false);
  });
});

describe("looksSigned", () => {
  it("spots signature keys case-insensitively", () => {
    expect(looksSigned("https://b.s3.example/k?X-Amz-Signature=abc")).toBe(true);
    expect(looksSigned("https://c.example/k?Key-Pair-Id=1")).toBe(true);
  });
  it("needs a companion for a bare sig", () => {
    expect(looksSigned("https://c.example/k?sig=1")).toBe(false);
    expect(looksSigned("https://c.example/k?sig=1&se=2026")).toBe(true);
    expect(looksSigned("https://c.example/k?a=1")).toBe(false);
  });
});

describe("previewMerge", () => {
  it("adds missing params in key order; target values win", () => {
    expect(previewMerge("https://a.example/?utm_source=own", { utm_source: "fb", utm_medium: "social", gclid: "g" }))
      .toBe("https://a.example/?utm_source=own&gclid=g&utm_medium=social");
  });
  it("skips empty values", () => {
    expect(previewMerge("https://a.example/", { a: "" })).toBe("https://a.example/");
  });
  it("leaves signed and non-web targets untouched", () => {
    expect(previewMerge("https://a.example/?signature=x", { a: "1" })).toBe("https://a.example/?signature=x");
    expect(previewMerge("mailto:x@y", { a: "1" })).toBe("mailto:x@y");
  });
});

describe("suggestions", () => {
  it("lists used values by frequency, then the common ones, without case duplicates", () => {
    const used = [
      "https://a.example/?utm_source=Partner",
      "https://a.example/?utm_source=zeta",
      "https://a.example/?utm_source=zeta",
      "https://a.example/?utm_source=alpha",
      "https://a.example/?other=1",
      "https://a.example/?utm_source=%20",
    ];
    const s = utmSuggestions("utm_source", used);
    expect(s.slice(0, 3)).toEqual(["zeta", "alpha", "Partner"]);
    expect(s).toContain("google");
    expect(s.filter((v) => v.toLowerCase() === "partner")).toEqual(["Partner"]);
    expect(utmSuggestions("utm_campaign", [])).toEqual([]);
  });

  it("filters prefix hits first and closes on an exact or empty query", () => {
    const list = ["social", "paid_social", "email", "sms"];
    expect(filterSuggestions(list, "so")).toEqual(["social", "paid_social"]);
    expect(filterSuggestions(list, " ")).toEqual([]);
    expect(filterSuggestions(list, "EMAIL")).toEqual([]);
    expect(filterSuggestions(list, "s")).toEqual(["social", "sms", "paid_social"]);
  });
});
