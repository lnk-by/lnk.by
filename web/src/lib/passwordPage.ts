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
// a bar saying that it is a preview. Continue (the button, or Enter in the field) explains what a visitor
// gets there instead of doing nothing. win: a tab opened in the click itself (popup blockers), filled once
// the page is rendered.
export interface PreviewTexts {
  note: string; // the bar above the page
  explain: string; // shown on Continue
  ok: string; // closes it
}

export function showPagePreview(win: Window, html: string, title: string, texts: PreviewTexts, dir: "ltr" | "rtl"): void {
  const d = win.document;
  d.title = title;
  d.documentElement.dir = dir;
  d.body.style.cssText = "margin:0;height:100vh;display:flex;flex-direction:column;font:13px system-ui,sans-serif";
  const bar = d.createElement("div");
  bar.textContent = texts.note;
  bar.style.cssText = "padding:8px 14px;background:#1b2030;color:#fff;text-align:center";
  const frame = d.createElement("iframe");
  frame.title = title;
  frame.setAttribute("sandbox", "allow-scripts");
  frame.srcdoc = withContinueExplainer(html, texts, dir);
  frame.style.cssText = "flex:1;width:100%;border:0";
  d.body.replaceChildren(bar, frame);
}

// The page's HTML with continueExplainer added at the end of its body.
export function withContinueExplainer(html: string, texts: PreviewTexts, dir: "ltr" | "rtl"): string {
  const code = `(${continueExplainer.toString()})(${JSON.stringify({ explain: texts.explain, ok: texts.ok, dir })});`;
  const script = `<script>${code.replace(/<\/(script)/gi, "<\\/$1").replace(/<!--/g, "<\\!--")}</script>`;
  return html.includes("</body>") ? html.replace("</body>", () => script + "</body>") : html + script;
}

// Runs INSIDE the preview frame (serialized with toString: nothing from outside its body). The sandbox
// blocks the form before any submit event, so the button's click and Enter in the field are caught.
export function continueExplainer(cfg: { explain: string; ok: string; dir: "ltr" | "rtl" }): void {
  const doc = document;
  let box: HTMLElement | null = null;
  const close = () => {
    if (box) box.remove();
    box = null;
  };
  const open = (e: Event) => {
    e.preventDefault();
    if (box) return;
    box = doc.createElement("div");
    box.className = "lnkby-preview-explain";
    box.setAttribute("role", "dialog");
    box.setAttribute("aria-modal", "true");
    box.style.cssText = "position:fixed;inset:0;z-index:1000;display:flex;align-items:center;justify-content:center;padding:16px;background:rgba(15,23,42,.45)";
    const card = doc.createElement("div");
    card.dir = cfg.dir;
    card.style.cssText = "max-width:360px;background:#fff;color:#0f172a;border-radius:14px;padding:20px 22px;box-shadow:0 12px 40px rgba(0,0,0,.3);font:15px/1.5 system-ui,sans-serif;text-align:start";
    const p = doc.createElement("p");
    p.style.cssText = "margin:0 0 16px";
    p.textContent = cfg.explain;
    const ok = doc.createElement("button");
    ok.type = "button";
    ok.textContent = cfg.ok;
    ok.style.cssText = "font:inherit;font-weight:600;padding:8px 18px;border:0;border-radius:8px;background:#4f46e5;color:#fff;cursor:pointer";
    ok.addEventListener("click", close);
    card.append(p, ok);
    box.appendChild(card);
    box.addEventListener("click", (ev) => { if (ev.target === box) close(); });
    doc.body.appendChild(box);
    ok.focus();
  };
  doc.addEventListener("click", (e) => {
    const t = e.target as Element | null;
    if (t && t.closest && t.closest("form [type=submit], .pw-submit")) open(e);
  }, true);
  doc.addEventListener("keydown", (e) => {
    if (e.key === "Escape") close();
    const t = e.target as Element | null;
    if (e.key === "Enter" && t && t.tagName === "INPUT" && t.closest && t.closest("form")) open(e);
  }, true);
}
