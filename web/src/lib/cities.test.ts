import { describe, expect, it } from "vitest";
import { cityText, geoAttribution, parseCity } from "./cities";

describe("cities", () => {
  it("splits a city value into country, region and city", () => {
    expect(parseCity("IL|Tel Aviv District|Tel Aviv")).toEqual({ country: "IL", region: "Tel Aviv District", city: "Tel Aviv" });
    expect(parseCity("DE||Berlin")).toEqual({ country: "DE", region: "", city: "Berlin" });
    expect(parseCity("Somewhere")).toEqual({ country: "", region: "", city: "Somewhere" });
  });

  it("reads a city with its region, without repeating it", () => {
    expect(cityText("IL|Tel Aviv District|Tel Aviv")).toBe("Tel Aviv, Tel Aviv District");
    expect(cityText("DE||Berlin")).toBe("Berlin");
    expect(cityText("DE|Berlin|Berlin")).toBe("Berlin");
    expect(cityText("(other)")).toBe("Other");
  });

  it("keeps a separator inside the city name (never stored, but never lost either)", () => {
    expect(parseCity("US|Ohio|A|B")).toEqual({ country: "US", region: "Ohio", city: "A|B" });
    expect(parseCity("IL|Haifa")).toEqual({ country: "", region: "", city: "IL|Haifa" });
  });

  it("words the attribution as each licence asks", () => {
    expect(geoAttribution("maxmind")?.text).toContain("GeoLite Data created by MaxMind");
    expect(geoAttribution("dbip")?.href).toBe("https://db-ip.com");
    expect(geoAttribution(undefined)).toBeNull();
    expect(geoAttribution("acme")).toBeNull();
  });
});
