import { describe, expect, it } from "vitest";
import { COUNTRY_CODES, countryName, countryOptions, flagEmoji } from "./countries";

describe("countries", () => {
  it("names a code, falls back to the code, empty for empty", () => {
    expect(countryName("DE")).toBe("Germany");
    expect(countryName("")).toBe("");
    expect(countryName("not-a-code")).toBe("not-a-code");
  });
  it("builds a flag from regional indicators", () => {
    expect(flagEmoji("il")).toBe("🇮🇱");
    expect(flagEmoji("USA")).toBe("");
  });
  it("offers every code sorted by name", () => {
    const opts = countryOptions();
    expect(opts).toHaveLength(COUNTRY_CODES.length);
    const names = opts.map((o) => o.name);
    expect(names).toEqual([...names].sort((a, b) => a.localeCompare(b, "en")));
    expect(opts.find((o) => o.code === "FR")).toEqual({ code: "FR", name: "France", flag: "🇫🇷" });
  });
});
