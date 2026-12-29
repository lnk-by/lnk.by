import { t } from "./i18n";

// City breakdown values (docs/ANALYTICS.md, "Cities"): the server sends a city as "country|region|city"
// ("IL|Tel Aviv District|Tel Aviv"; the region may be empty), so a city name is never ambiguous
// (Springfield). The same string is the filter value (filter=city:<value>).

export interface CityParts {
  country: string;
  region: string;
  city: string;
}

/** The parts of a city value; a value without separators is a bare city name. */
export function parseCity(v: string): CityParts {
  const parts = v.split("|");
  if (parts.length < 3) return { country: "", region: "", city: v };
  return { country: parts[0], region: parts[1], city: parts.slice(2).join("|") };
}

/** A city value as text: "Tel Aviv, Tel Aviv District" ((other) as Other). */
export function cityText(v: string): string {
  if (v === "(other)") return t("Other");
  const p = parseCity(v);
  return p.region && p.region !== p.city ? `${p.city}, ${p.region}` : p.city;
}

/** The text of the GeoIP database's attribution, as its licence words it (left in English on purpose:
 * it is a licence notice, not UI copy), and where it links. null: no attribution is due. */
export function geoAttribution(vendor?: string): { text: string; href: string } | null {
  switch (vendor) {
    case "maxmind":
      // GeoLite EULA, section 3 (the example attribution)
      return { text: "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com.", href: "https://www.maxmind.com" };
    case "dbip":
      // DB-IP Lite, CC BY 4.0: the attribution link DB-IP asks for
      return { text: "IP Geolocation by DB-IP", href: "https://db-ip.com" };
  }
  return null;
}
