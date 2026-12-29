// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { linkKind, Markdown, parseBlocks } from "./markdown";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
afterEach(() => { host?.remove(); host = null; });

function render(text: string, onNavigate = vi.fn()) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(<Markdown text={text} onNavigate={onNavigate} />));
  return host;
}

describe("parseBlocks", () => {
  it("splits paragraphs, headings, lists and code", () => {
    expect(parseBlocks("# Title\nline one\nline two\n\n- a\n- b\n\n1. x\n2. y\n```\ncode <b>\n```")).toEqual([
      { kind: "h", text: "Title" },
      { kind: "p", text: "line one line two" },
      { kind: "ul", items: ["a", "b"] },
      { kind: "ol", items: ["x", "y"] },
      { kind: "code", text: "code <b>" },
    ]);
  });
});

describe("linkKind", () => {
  it("classifies targets", () => {
    expect(linkKind("/analytics")).toBe("app");
    expect(linkKind("//evil.example")).toBe("unsafe");
    expect(linkKind("https://lnk.by/docs")).toBe("external");
    expect(linkKind("mailto:support@lnk.by")).toBe("external");
    expect(linkKind("javascript:alert(1)")).toBe("unsafe");
    expect(linkKind("JAVASCRIPT:alert(1)")).toBe("unsafe");
    expect(linkKind("data:text/html,<script>")).toBe("unsafe");
  });
});

describe("Markdown", () => {
  it("never renders raw HTML", () => {
    const el = render('Hello <script>alert(1)</script> <img src=x onerror="alert(2)"> **bold**');
    expect(el.querySelector("script")).toBeNull();
    expect(el.querySelector("img")).toBeNull();
    expect(el.textContent).toContain("<script>alert(1)</script>");
    expect(el.querySelector("strong")?.textContent).toBe("bold");
  });

  it("drops unsafe link schemes and keeps the label as text", () => {
    const el = render("[click me](javascript:alert(1)) and [data](data:text/html,x)");
    expect(el.querySelectorAll("a")).toHaveLength(0);
    expect(el.textContent).toContain("click me");
  });

  it("navigates in the app for in-app links and opens external ones in a new tab", () => {
    const nav = vi.fn();
    const el = render("Open [Analytics](/analytics) or [docs](https://example.com).", nav);
    const [app, ext] = [...el.querySelectorAll("a")];
    act(() => app.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true })));
    expect(nav).toHaveBeenCalledWith("/analytics");
    expect(ext.getAttribute("target")).toBe("_blank");
    expect(ext.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it("renders inline code, italics and lists", () => {
    const el = render("Use `qr=` and *care*\n\n- one\n- **two**");
    expect(el.querySelector("code")?.textContent).toBe("qr=");
    expect(el.querySelector("em")?.textContent).toBe("care");
    expect(el.querySelectorAll("li")).toHaveLength(2);
  });
});
