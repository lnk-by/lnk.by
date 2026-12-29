// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "../lib/session";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { inboxUnreadCount: vi.fn(), inbox: vi.fn(), markInboxRead: vi.fn(), markInboxAllRead: vi.fn() };
vi.mock("../api/client", () => ({ api }));
const { InboxBell, INBOX_CHANGED, openInboxItem } = await import("./InboxBell");

let host: HTMLDivElement | null = null;
let root: ReturnType<typeof createRoot> | null = null;
function Where() {
  return <i className="where">{useLocation().pathname}</i>;
}
function render() {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(
    <MemoryRouter><Routes><Route path="*" element={<><InboxBell /><Where /></>} /></Routes></MemoryRouter>,
  ));
}
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
const bell = () => host!.querySelector<HTMLButtonElement>(".bell-btn")!;

const item = (over: object = {}) => ({
  id: "i1", key: "limit:maxShortURLs", severity: "warn", read: false, resolved: false, createdAt: new Date().toISOString(),
  title: "Almost full", body: "4 of 5 links", source: "announcement", audience: "everyone", link: "/plan", ...over,
});

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  Object.values(api).forEach((f) => f.mockReset());
  api.markInboxRead.mockResolvedValue(undefined);
  api.markInboxAllRead.mockResolvedValue(undefined);
});
// unmount, so an old bell's listeners don't answer the next test's events
afterEach(() => { act(() => root?.unmount()); root = null; host?.remove(); host = null; });

describe("InboxBell", () => {
  it("shows the unread count and refreshes when the inbox changes", async () => {
    api.inboxUnreadCount.mockResolvedValueOnce(3).mockResolvedValueOnce(0);
    render();
    await flush();
    expect(bell().getAttribute("aria-label")).toBe("Inbox: 3 unread");
    expect(host!.querySelector(".bell-badge")?.textContent).toBe("3");
    act(() => { window.dispatchEvent(new Event(INBOX_CHANGED)); });
    await flush();
    expect(bell().getAttribute("aria-label")).toBe("Inbox");
    expect(host!.querySelector(".bell-badge")).toBeNull();
  });

  it("lists the latest items and marks all read", async () => {
    api.inboxUnreadCount.mockResolvedValue(1);
    api.inbox.mockResolvedValue({ items: [item(), item({ id: "i2", read: true, resolved: true, severity: "info" })] });
    render();
    await flush();
    click(bell());
    expect(host!.textContent).toContain("Loading…");
    await flush();
    expect(api.inbox).toHaveBeenCalledWith({ limit: 8 });
    const lines = host!.querySelectorAll(".inbox-line");
    expect(lines).toHaveLength(2);
    expect(lines[0].className).toContain("unread");
    expect(lines[1].textContent).toContain("Resolved");
    click(btn("Mark all read"));
    await flush();
    expect(api.markInboxAllRead).toHaveBeenCalled();
    expect(host!.querySelectorAll(".inbox-line.unread")).toHaveLength(0);
    expect(btn("Mark all read").disabled).toBe(true);
  });

  it("says when the inbox is empty or fails, and closes on Escape", async () => {
    api.inboxUnreadCount.mockResolvedValue(0);
    api.inbox.mockResolvedValueOnce({ items: [] }).mockRejectedValueOnce(new Error("x"));
    render();
    click(bell());
    await flush();
    expect(host!.textContent).toContain("Nothing here");
    act(() => { document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
    expect(host!.querySelector(".inbox-pop")).toBeNull();
    click(bell());
    await flush();
    expect(host!.textContent).toContain("Couldn't load the inbox.");
    click(btn("See all"));
    expect(host!.querySelector(".where")?.textContent).toBe("/inbox");
  });
});

describe("openInboxItem", () => {
  it("marks an unread item read and announces the change", async () => {
    const changed = vi.fn();
    window.addEventListener(INBOX_CHANGED, changed);
    const navigate = vi.fn();
    await openInboxItem(item({ link: "" }) as never, navigate);
    window.removeEventListener(INBOX_CHANGED, changed);
    expect(api.markInboxRead).toHaveBeenCalledWith("i1");
    expect(changed).toHaveBeenCalledOnce();
    await openInboxItem(item({ read: true }) as never, navigate);
    expect(api.markInboxRead).toHaveBeenCalledOnce();
  });
});
