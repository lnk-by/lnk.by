// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, BASE } from "../api/client";
import { session } from "../lib/session";
import ExtensionConnect from "./ExtensionConnect";

const api = vi.hoisted(() => ({ extensionToken: vi.fn() }));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function Where() {
  const l = useLocation();
  return <div id="where">{l.pathname + l.search}</div>;
}

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(path: string, pattern: string, el: ReactElement) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<MemoryRouter initialEntries={[path]}><Routes><Route path={pattern} element={el} /><Route path="*" element={<Where />} /></Routes></MemoryRouter>));
  await flush();
}
const $ = <T extends Element = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const err = () => $(".err")?.textContent ?? null;
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

const NONCE = "abcdefghijklmnop1234";
const open = (hash: string) => mount(`/extension/connect${hash}`, "/extension/connect", <ExtensionConnect />);

beforeEach(() => { localStorage.clear(); session.signOut(); api.extensionToken.mockReset(); });

describe("ExtensionConnect", () => {
  it("refuses a page opened without the extension's code", async () => {
    session.signIn("t", "a@x.example");
    await open("#n=short");
    expect(err()).toBe("Open this page from the lnk.by extension (its Connect button).");
    expect(api.extensionToken).not.toHaveBeenCalled();
  });

  it("sends a signed-out visitor to sign in, coming back with the code", async () => {
    await open(`#n=${NONCE}`);
    expect(where()).toBe(`/login?next=${encodeURIComponent(`/extension/connect#n=${NONCE}`)}`);
  });

  it("hands the token over in an element tagged with the code, escaping <", async () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o1");
    api.extensionToken.mockResolvedValue({ accessToken: "ext</script>", email: "a@x.example", expiresIn: 60 });
    const before = Date.now();
    await open(`#n=${NONCE}`);
    const el = $<HTMLScriptElement>("#lnkby-extension-handoff")!;
    expect(el.dataset.nonce).toBe(NONCE);
    expect(el.innerHTML).not.toContain("</script>");
    const h = JSON.parse(el.innerHTML.replace(/\\u003c/g, "<"));
    expect(h).toMatchObject({ token: "ext</script>", email: "a@x.example", orgId: "o1", appUrl: window.location.origin, apiBase: new URL(BASE, window.location.origin).toString().replace(/\/$/, "") });
    expect(h.expiresAt).toBeGreaterThanOrEqual(before + 60_000);
    expect(api.extensionToken).toHaveBeenCalledTimes(1);
  });

  it("shows why the token couldn't be made", async () => {
    session.signIn("t", "a@x.example");
    api.extensionToken.mockRejectedValue(new ApiError(403, "extension disabled"));
    await open(`#n=${NONCE}`);
    expect(err()).toBe("extension disabled");
  });
});
