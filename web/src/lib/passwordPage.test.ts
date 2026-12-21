import { describe, expect, it } from "vitest";
import type { LandingPage } from "../api/types";
import { choosesPasswordPage, passwordPageChoice, passwordPages } from "./passwordPage";

const page = (id: string, name: string, template: string) => ({ id, name, template }) as LandingPage;

describe("password pages", () => {
  const pages = [page("1", "Zeta", "password"), page("2", "Promo", "landing"), page("3", "Alpha", "password")];

  it("lists only the password-template pages, by name", () => {
    expect(passwordPages(pages).map((p) => p.id)).toEqual(["3", "1"]);
  });

  it("offers the choice while the link keeps or gets a password", () => {
    expect(choosesPasswordPage(true, { pw: "", clear: false })).toBe(true);
    expect(choosesPasswordPage(true, { pw: "", clear: true })).toBe(false);
    expect(choosesPasswordPage(false, { pw: "", clear: false })).toBe(false);
    expect(choosesPasswordPage(false, { pw: "s", clear: false })).toBe(true);
  });

  it("falls back to the built-in form for a missing page", () => {
    const pw = passwordPages(pages);
    expect(passwordPageChoice("3", pw)).toBe("3");
    expect(passwordPageChoice("2", pw)).toBe("");
    expect(passwordPageChoice("gone", pw)).toBe("");
    expect(passwordPageChoice(null, pw)).toBe("");
    expect(passwordPageChoice(undefined, pw)).toBe("");
  });
});
