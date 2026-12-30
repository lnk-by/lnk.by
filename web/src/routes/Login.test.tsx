// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import Login from "./Login";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const { api, cfg } = vi.hoisted(() => ({
  api: { login: vi.fn(), devLogin: vi.fn(), requestCode: vi.fn(), verifyCode: vi.fn(), resendVerification: vi.fn() },
  cfg: { value: { authMode: "", oauthProviders: [] as string[], mailEnabled: false, passwordMinLength: 10, passwordRequireMixed: true } },
}));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
vi.mock("../lib/config", async (orig) => ({ ...(await orig<typeof import("../lib/config")>()), getAuthConfig: async () => cfg.value }));

function Where() {
  const l = useLocation();
  return <div id="where">{l.pathname + l.search}</div>;
}

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(path: string, el: ReactElement = <Login />) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<MemoryRouter initialEntries={[path]}><Routes><Route path="/login" element={el} /><Route path="*" element={<Where />} /></Routes></MemoryRouter>));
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
const click = async (text: string) => {
  const b = [...host.querySelectorAll("button, a")].find((x) => x.textContent === text) as HTMLElement;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};
const err = () => $(".err")?.textContent ?? null;

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  Object.values(api).forEach((f) => f.mockReset());
  cfg.value = { authMode: "", oauthProviders: [], mailEnabled: false, passwordMinLength: 10, passwordRequireMixed: true };
});
afterEach(() => { act(() => root.unmount()); host.remove(); });

describe("Login, dev mode", () => {
  it("signs in password-less with the trimmed email and goes to next", async () => {
    api.devLogin.mockResolvedValue({ accessToken: "tok" });
    await mount("/login?next=/campaigns");
    expect($("#password")).toBeNull();
    expect($("button.btn-primary")!.textContent).toBe("Continue");
    type("#email", "  a@x.example ");
    await submit();
    expect(api.devLogin).toHaveBeenCalledWith("a@x.example");
    expect(session.token).toBe("tok");
    expect(session.email).toBe("a@x.example");
    expect($("#where")!.textContent).toBe("/campaigns");
  });

  it("does nothing without an email", async () => {
    await mount("/login");
    await submit();
    expect(api.devLogin).not.toHaveBeenCalled();
  });

  it("explains a server without dev login", async () => {
    api.devLogin.mockRejectedValue(new ApiError(404, "not found"));
    await mount("/login?email=a@x.example");
    expect($<HTMLInputElement>("#email")!.value).toBe("a@x.example");
    await submit();
    expect(err()).toBe("Dev login is not enabled on the server (set AUTH_MODE=dev).");
    expect(session.isLoggedIn).toBe(false);
  });

  it("shows the OAuth error it was sent back with", async () => {
    await mount("/login?authError=denied");
    expect(err()).toBe("Sign-in was cancelled.");
  });
});

describe("Login, local mode", () => {
  beforeEach(() => { cfg.value = { ...cfg.value, authMode: "local" }; });

  it("signs in with email and password and lands on /", async () => {
    api.login.mockResolvedValue({ accessToken: "t2", email: "a@x.example" });
    await mount("/login");
    type("#email", "a@x.example");
    type("#password", "secret pw");
    await submit();
    expect(api.login).toHaveBeenCalledWith("a@x.example", "secret pw");
    expect(session.email).toBe("a@x.example");
    expect($("#where")!.textContent).toBe("/");
  });

  it("asks to verify an unverified email and resends the link", async () => {
    api.login.mockRejectedValue(new ApiError(403, "email not verified"));
    api.resendVerification.mockResolvedValue({});
    await mount("/login");
    type("#email", "a@x.example");
    await submit();
    expect(err()).toBe("Please verify your email before signing in.");
    await click("Resend verification email");
    expect(api.resendVerification).toHaveBeenCalledWith("a@x.example");
    expect(host.textContent).toContain("Verification email sent.");
  });

  it("shows the server's message for other failures", async () => {
    api.login.mockRejectedValue(new ApiError(401, "wrong password"));
    await mount("/login");
    type("#email", "a@x.example");
    await submit();
    expect(err()).toBe("wrong password");
    expect(session.isLoggedIn).toBe(false);
  });

  it("links to signup and reset carrying the email and next", async () => {
    await mount("/login?next=/plan");
    type("#email", "a@x.example");
    const hrefs = [...host.querySelectorAll("a")].map((a) => a.getAttribute("href"));
    expect(hrefs).toContain("/forgot?email=a%40x.example");
    expect(hrefs).toContain("/signup?email=a%40x.example&next=%2Fplan");
    expect($("button.linklike")).toBeNull(); // no mail transport: no sign-in code
  });

  it("signs in with an emailed code when the server can send mail", async () => {
    cfg.value = { ...cfg.value, mailEnabled: true };
    api.requestCode.mockResolvedValue({});
    api.verifyCode.mockResolvedValue({ accessToken: "t3", email: "a@x.example" });
    await mount("/login");
    await click("Email me a sign-in code");
    expect(err()).toBe("Enter your email first.");
    expect(api.requestCode).not.toHaveBeenCalled();
    type("#email", " a@x.example ");
    await click("Email me a sign-in code");
    expect(api.requestCode).toHaveBeenCalledWith("a@x.example");
    expect($<HTMLInputElement>("#email")!.disabled).toBe(true);
    type("#code", "12a3-456");
    expect($<HTMLInputElement>("#code")!.value).toBe("123456");
    await submit();
    expect(api.verifyCode).toHaveBeenCalledWith("a@x.example", "123456");
    expect(session.token).toBe("t3");
  });

  it("goes back to the password from the code step, and reports a failed send", async () => {
    cfg.value = { ...cfg.value, mailEnabled: true };
    api.requestCode.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error("mail down"));
    await mount("/login");
    type("#email", "a@x.example");
    await click("Email me a sign-in code");
    await click("Resend code");
    expect(err()).toBe("mail down");
    await click("Use password instead");
    expect($("#code")).toBeNull();
    expect($("#password")).not.toBeNull();
    expect(err()).toBeNull();
  });
});
