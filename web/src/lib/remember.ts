// A password-protected link's "remember the unlock for" setting (docs/LINK_PASSWORD.md): edited as a number
// and a unit, stored as seconds (passwordRememberSeconds; 0 = ask every time, null = the platform default).
import { t } from "./i18n";

export type RememberUnit = "seconds" | "minutes" | "hours" | "days";
export const REMEMBER_UNITS: RememberUnit[] = ["seconds", "minutes", "hours", "days"];
export const UNIT_SECONDS: Record<RememberUnit, number> = { seconds: 1, minutes: 60, hours: 3600, days: 86400 };
export const MAX_REMEMBER_SECONDS = 365 * 86400; // mirrors linkpassword.MaxRemember

export interface RememberParts {
  amount: string; // the number field's text; "" = the default
  unit: RememberUnit;
}

// The largest unit that divides the seconds evenly: 86400 → 1 day, 5400 → 90 minutes, 90 → 90 seconds.
// 0 keeps "hours".
export function toParts(seconds: number): RememberParts {
  if (seconds <= 0) return { amount: "0", unit: "hours" };
  for (const unit of ["days", "hours", "minutes"] as const) {
    if (seconds % UNIT_SECONDS[unit] === 0) return { amount: String(seconds / UNIT_SECONDS[unit]), unit };
  }
  return { amount: String(Math.round(seconds)), unit: "seconds" };
}

export type RememberValue = { seconds: number | null } | { error: string };

// The seconds to save: null for an empty field (the default), or an error to show next to the field.
export function fromParts(p: RememberParts): RememberValue {
  const s = p.amount.trim();
  if (s === "") return { seconds: null };
  if (!/^\d+$/.test(s)) return { error: t("Enter a whole number (0: ask every time).") };
  const seconds = Number(s) * UNIT_SECONDS[p.unit];
  if (seconds > MAX_REMEMBER_SECONDS) return { error: t("At most 365 days.") };
  return { seconds };
}

// A duration in words, e.g. "12 hours", "1 day", "90 minutes", "45 seconds"; 0 → "ask every time".
export function describeRemember(seconds: number): string {
  if (seconds <= 0) return t("ask every time");
  const p = toParts(seconds);
  const count = Number(p.amount);
  switch (p.unit) {
    case "days": return t("{count} days", { count });
    case "hours": return t("{count} hours", { count });
    case "minutes": return t("{count} minutes", { count });
    default: return t("{count} seconds", { count });
  }
}
