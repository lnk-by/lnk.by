import { displayName, t } from "../lib/i18n";
// Country names and flags for the analytics breakdowns. Country keys are ISO alpha-2 (or "UNKNOWN"); names come from the
// built-in Intl.DisplayNames (no bundled country table) and flags from the regional-indicator
// codepoints.

const regionNames = { of: (code: string) => displayName("region", code) }; // in the UI language

const isCode = (c: string) => /^[A-Z]{2}$/.test(c);

export function countryName(code: string): string {
  if (!isCode(code)) return code === "UNKNOWN" ? t("Unknown") : code;
  try {
    return regionNames?.of(code) ?? code;
  } catch {
    return code;
  }
}

// Emoji flag from the ISO code; a globe for unknown. (Some platforms — notably Windows Chrome —
// don't render flag emoji and will show the two letters instead, which is still legible.)
export function flagEmoji(code: string): string {
  if (!isCode(code)) return "🌐";
  return String.fromCodePoint(...[...code].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
}
