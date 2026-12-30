// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import VerifyEmail from "./VerifyEmail";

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
const err = () => $(".err")?.textContent ?? null;
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("VerifyEmail", () => {
  it("verifies once, signs in and goes home", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      api.verifyEmail.mockResolvedValue({ accessToken: "tok", email: "a@x.example" });
      await mount("/verify?token=v1", "/verify", <VerifyEmail />);
      expect(api.verifyEmail).toHaveBeenCalledTimes(1);
      expect(api.verifyEmail).toHaveBeenCalledWith("v1");
      expect(session.email).toBe("a@x.example");
      expect(host.textContent).toContain("Verified!");
      await act(async () => { vi.advanceTimersByTime(1000); });
      expect(where()).toBe("/");
    } finally {
      vi.useRealTimers();
    }
  });

  it("reports an invalid or missing token", async () => {
    await mount("/verify", "/verify", <VerifyEmail />);
    expect(err()).toBe("This verification link is invalid or has expired.");
    expect(api.verifyEmail).not.toHaveBeenCalled();
    act(() => root.unmount()); host.remove();
    api.verifyEmail.mockRejectedValue(new ApiError(400, "expired"));
    await mount("/verify?token=old", "/verify", <VerifyEmail />);
    expect(err()).toBe("This verification link is invalid or has expired.");
    expect(session.isLoggedIn).toBe(false);
  });
});
