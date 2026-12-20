// Money in the UI. The API sends integer minor units (cents, agorot) plus an ISO-4217 code; this turns
// them into display text in the UI language. Division happens only here, for display.
import { fmtNum } from "./i18n";

const digitsCache = new Map<string, number>();

// The number of minor-unit digits of a currency (2 for USD/ILS, 0 for JPY).
export function currencyDigits(currency: string): number {
  let d = digitsCache.get(currency);
  if (d === undefined) {
    try {
      d = new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
    } catch {
      d = 2;
    }
    digitsCache.set(currency, d);
  }
  return d;
}

// formatMoney(1990, "USD") → "$19.90"; whole amounts drop the fraction ("$19"), unless exact is set.
export function formatMoney(minor: number, currency: string, exact = false): string {
  const digits = currencyDigits(currency);
  const value = minor / 10 ** digits;
  const whole = minor % 10 ** digits === 0;
  return fmtNum(value, {
    style: "currency",
    currency,
    minimumFractionDigits: whole && !exact ? 0 : digits,
    maximumFractionDigits: digits,
  });
}

// parseMoney("19.90", "USD") → 1990; null when it isn't an amount. Exact: no floating-point rounding.
export function parseMoney(text: string, currency: string): number | null {
  const s = text.trim().replace(",", ".");
  if (!/^\d+(\.\d+)?$/.test(s)) return null;
  const digits = currencyDigits(currency);
  const [int, frac = ""] = s.split(".");
  if (frac.length > digits) return null;
  return Number(int) * 10 ** digits + Number((frac + "0".repeat(digits)).slice(0, digits) || "0");
}

// The amount as plain text for an input field ("19.90"), no currency sign.
export function moneyInput(minor: number, currency: string): string {
  const digits = currencyDigits(currency);
  if (digits === 0) return String(minor);
  const s = String(Math.abs(minor)).padStart(digits + 1, "0");
  return (minor < 0 ? "-" : "") + s.slice(0, -digits) + "." + s.slice(-digits);
}
