// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import ForgotPassword from "./ForgotPassword";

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
afterEach(() => { act(() => root.unmount()); host.remove(); });

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("ForgotPassword", () => {
  it("always confirms, so it never reveals whether the account exists", async () => {
    api.requestReset.mockRejectedValue(new ApiError(404, "no such user"));
    await mount("/forgot?email=a@x.example", "/forgot", <ForgotPassword />);
    expect($<HTMLInputElement>("#email")!.value).toBe("a@x.example");
    type("#email", " b@x.example ");
    await submit();
    expect(api.requestReset).toHaveBeenCalledWith("b@x.example");
    expect(host.textContent).toContain("we've sent a reset link");
    expect($("strong")!.textContent!.trim()).toBe("b@x.example");
    expect($("#email")).toBeNull();
  });
});
