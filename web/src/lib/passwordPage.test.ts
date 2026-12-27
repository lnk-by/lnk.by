import { describe, expect, it } from "vitest";
import type { LandingPage } from "../api/types";
import { choosesPasswordPage, passwordPageChoice, passwordPages, showPagePreview, showsPasswordPage } from "./passwordPage";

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

describe("password page usage and preview", () => {
  it("counts a link only while it is protected", () => {
    expect(showsPasswordPage({ hasPassword: true, passwordPageId: "p1" }, "p1")).toBe(true);
    expect(showsPasswordPage({ hasPassword: false, passwordPageId: "p1" }, "p1")).toBe(false); // password removed
    expect(showsPasswordPage({ hasPassword: true, passwordPageId: "p2" }, "p1")).toBe(false);
    expect(showsPasswordPage({ hasPassword: true, passwordPageId: null }, "p1")).toBe(false);
  });

  it("previews in a sandboxed frame that can run the eye button but not submit the form", () => {
    const doc = document.implementation.createHTMLDocument("");
    showPagePreview({ document: doc } as unknown as Window, "<form><input></form>", "Members", "Preview note", "rtl");
    const frame = doc.querySelector("iframe")!;
    expect(doc.title).toBe("Members");
    expect(doc.documentElement.dir).toBe("rtl");
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
    expect(frame.srcdoc).toBe("<form><input></form>");
    expect(doc.body.textContent).toContain("Preview note");
  });
});
