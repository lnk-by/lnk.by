// Custom password pages (docs/LINK_PASSWORD.md, "Custom password page"): landing pages of the
// "password" template, shown by a protected link's password gate instead of the built-in form.
import type { LandingPage } from "../api/types";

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
