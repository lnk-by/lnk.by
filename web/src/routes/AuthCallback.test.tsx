// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "../lib/session";
import AuthCallback from "./AuthCallback";

const api = vi.hoisted(() => ({ requestReset: vi.fn(), resetPassword: vi.fn(), verifyEmail: vi.fn() }));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
vi.mock("../lib/config", async (orig) => ({
  ...(await orig<typeof import("../lib/config")>()),
  getAuthConfig: async () => ({ authMode: "local", oauthProviders: [], mailEnabled: true, passwordMinLength: 8, passwordRequireMixed: true }),
}));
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
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("AuthCallback", () => {
  const jwt = (payload: object) => `h.${btoa(JSON.stringify(payload))}.s`;

  it("stores the token, reads the email from it, and follows a local next", async () => {
    await mount(`/auth/callback?token=${jwt({ email: "a@x.example" })}&next=/plan`, "/auth/callback", <AuthCallback />);
    expect(session.isLoggedIn).toBe(true);
    expect(session.email).toBe("a@x.example");
    expect(where()).toBe("/plan");
  });

  it("refuses an off-site next and tolerates an unreadable token", async () => {
    await mount("/auth/callback?token=opaque&next=https://evil.example/", "/auth/callback", <AuthCallback />);
    expect(session.token).toBe("opaque");
    expect(session.email).toBe("");
    expect(where()).toBe("/");
  });

  it("sends a callback without a token back to sign-in with an error", async () => {
    await mount("/auth/callback", "/auth/callback", <AuthCallback />);
    expect(session.isLoggedIn).toBe(false);
    expect(where()).toBe("/login?authError=failed");
  });
});
