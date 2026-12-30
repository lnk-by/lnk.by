// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import ResetPassword from "./ResetPassword";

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
function type(sel: string, v: string) {
  const el = $<HTMLInputElement>(sel)!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, v);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const submit = async () => { act(() => { $("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); }); await flush(); };
const err = () => $(".err")?.textContent ?? null;
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("ResetPassword", () => {
  it("flags a link without a token and disables the form", async () => {
    await mount("/reset", "/reset", <ResetPassword />);
    expect(err()).toBe("This reset link is invalid.");
    expect($<HTMLInputElement>("#password")!.disabled).toBe(true);
    expect($<HTMLButtonElement>("button")!.disabled).toBe(true);
  });

  it("sets the new password and returns to sign-in", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      api.resetPassword.mockResolvedValue({});
      await mount("/reset?token=tk", "/reset", <ResetPassword />);
      expect($<HTMLInputElement>("#password")!.placeholder).toBe("At least 8 characters, with a digit or symbol");
      type("#password", "n3w-password");
      await submit();
      expect(api.resetPassword).toHaveBeenCalledWith("tk", "n3w-password");
      expect(host.textContent).toContain("Password updated.");
      await act(async () => { vi.advanceTimersByTime(1300); });
      expect(where()).toBe("/login");
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows why the reset failed", async () => {
    api.resetPassword.mockRejectedValueOnce(new ApiError(400, "password too weak")).mockRejectedValueOnce(new Error("x"));
    await mount("/reset?token=tk", "/reset", <ResetPassword />);
    await submit();
    expect(err()).toBe("password too weak");
    await submit();
    expect(err()).toBe("Could not reset the password.");
  });
});
