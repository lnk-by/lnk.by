import { describe, expect, it } from "vitest";
import { currencyDigits, formatMoney, moneyInput, parseMoney } from "./money";

describe("money", () => {
  it("knows minor-unit digits", () => {
    expect(currencyDigits("USD")).toBe(2);
    expect(currencyDigits("JPY")).toBe(0);
    expect(currencyDigits("not a currency")).toBe(2);
  });

  it("parses amounts exactly, in minor units", () => {
    expect(parseMoney("19.90", "USD")).toBe(1990);
    expect(parseMoney(" 19,9 ", "USD")).toBe(1990);
    expect(parseMoney("19", "USD")).toBe(1900);
    expect(parseMoney("0.07", "USD")).toBe(7);
    expect(parseMoney("1.005", "USD")).toBeNull(); // more digits than the currency has
    expect(parseMoney("12.5", "JPY")).toBeNull();
    expect(parseMoney("1200", "JPY")).toBe(1200);
    for (const bad of ["", "abc", "-1", "1.", ".5", "1e3"]) expect(parseMoney(bad, "USD")).toBeNull();
  });

  it("renders input text that parses back", () => {
    expect(moneyInput(1990, "USD")).toBe("19.90");
    expect(moneyInput(5, "USD")).toBe("0.05");
    expect(moneyInput(-5, "USD")).toBe("-0.05");
    expect(moneyInput(1200, "JPY")).toBe("1200");
    for (const n of [0, 1, 99, 100, 123456]) expect(parseMoney(moneyInput(n, "USD"), "USD")).toBe(n);
  });

  it("formats whole amounts without a fraction unless exact", () => {
    expect(formatMoney(1990, "USD")).toBe("$19.90");
    expect(formatMoney(1900, "USD")).toBe("$19");
    expect(formatMoney(1900, "USD", true)).toBe("$19.00");
  });
});
