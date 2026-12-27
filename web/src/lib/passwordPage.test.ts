import { describe, expect, it } from "vitest";
import type { LandingPage } from "../api/types";
import { choosesPasswordPage, continueExplainer, passwordPageChoice, passwordPages, showPagePreview, showsPasswordPage, withContinueExplainer } from "./passwordPage";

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
    const texts = { note: "Preview note", explain: "Only a preview", ok: "OK" };
    showPagePreview({ document: doc } as unknown as Window, "<body><form><input></form></body>", "Members", texts, "rtl");
    const frame = doc.querySelector("iframe")!;
    expect(doc.title).toBe("Members");
    expect(doc.documentElement.dir).toBe("rtl");
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
    expect(frame.srcdoc).toMatch(/^<body><form><input><\/form><script>\(function continueExplainer/);
    expect(doc.body.textContent).toContain("Preview note");
  });
});

describe("Continue in the preview", () => {
  const texts = { note: "n", explain: "Visitors go on to the target </script> <!--", ok: "Got it" };
  const dialog = () => document.querySelector(".lnkby-preview-explain");
  const fire = (el: Element, e: Event) => el.dispatchEvent(e);

  it("the script cannot be closed early by the texts", () => {
    const s = withContinueExplainer("<body></body>", texts, "ltr");
    const code = s.slice(s.indexOf("<script>") + 8, s.lastIndexOf("</script>"));
    expect(code).not.toMatch(/<\/script|<!--/i);
  });

  it("explains on the button and on Enter; OK, Escape and the backdrop close it", () => {
    document.body.innerHTML = `<form><input id="pw"><button class="pw-submit" type="submit">Continue</button></form>`;
    continueExplainer({ explain: "Visitors go on to the target", ok: "Got it", dir: "ltr" });
    const click = new MouseEvent("click", { bubbles: true, cancelable: true });
    fire(document.querySelector(".pw-submit")!, click);
    expect(click.defaultPrevented).toBe(true);
    expect(dialog()?.textContent).toContain("Visitors go on to the target");
    (dialog()!.querySelector("button") as HTMLButtonElement).click();
    expect(dialog()).toBeNull();

    const enter = new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true });
    fire(document.getElementById("pw")!, enter);
    expect(enter.defaultPrevented).toBe(true);
    expect(dialog()).not.toBeNull();
    fire(document.body, new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(dialog()).toBeNull();

    fire(document.querySelector(".pw-submit")!, new MouseEvent("click", { bubbles: true, cancelable: true }));
    fire(dialog()!, new MouseEvent("click", { bubbles: true }));
    expect(dialog()).toBeNull();
  });
});
