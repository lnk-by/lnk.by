// Custom password pages (docs/LINK_PASSWORD.md, "Custom password page"): landing pages of the
// "password" template, shown by a protected link's password gate instead of the built-in form.
import type { LandingPage, ShortURL } from "../api/types";

export const PASSWORD_TEMPLATE = "password";

// The org's password pages, by name — the choices of the link editor's "Password page" select.
export function passwordPages(pages: LandingPage[]): LandingPage[] {
  return pages
    .filter((p) => p.template === PASSWORD_TEMPLATE)
    .sort((a, b) => a.name.localeCompare(b.name));
}

// The link editor shows the password-page choice while the link has a password that stays, or is
// getting one now.
export function choosesPasswordPage(hasPassword: boolean, edit: { pw: string; clear: boolean }): boolean {
  return (hasPassword && !edit.clear) || edit.pw !== "";
}

// The select's value for a link's passwordPageId: "" (the built-in form) when it has none or the
// chosen page is no longer one of the org's password pages (e.g. it was deleted).
export function passwordPageChoice(id: string | null | undefined, pages: LandingPage[]): string {
  return id && pages.some((p) => p.id === id) ? id : "";
}

// The links that show a password page: protected links that chose it. A link whose password was removed
// keeps its choice (it comes back with a new password) but shows no page meanwhile.
export function showsPasswordPage(link: Pick<ShortURL, "hasPassword" | "passwordPageId">, pageId: string): boolean {
  return !!link.hasPassword && link.passwordPageId === pageId;
}

// A password page has no address of its own (the password gate renders it per visit), so "Preview" opens
// its rendering in a new tab: in a sandboxed frame (scripts for the eye button, no form submission), under
// a bar saying that it is a preview. win: a tab opened in the click itself (popup blockers), filled once
// the page is rendered.
export function showPagePreview(win: Window, html: string, title: string, note: string, dir: "ltr" | "rtl"): void {
  const d = win.document;
  d.title = title;
  d.documentElement.dir = dir;
  d.body.style.cssText = "margin:0;height:100vh;display:flex;flex-direction:column;font:13px system-ui,sans-serif";
  const bar = d.createElement("div");
  bar.textContent = note;
  bar.style.cssText = "padding:8px 14px;background:#1b2030;color:#fff;text-align:center";
  const frame = d.createElement("iframe");
  frame.title = title;
  frame.setAttribute("sandbox", "allow-scripts");
  frame.srcdoc = html;
  frame.style.cssText = "flex:1;width:100%;border:0";
  d.body.replaceChildren(bar, frame);
}
