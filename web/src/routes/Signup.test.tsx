// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import Signup from "./Signup";

const api = vi.hoisted(() => ({ signup: vi.fn() }));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
vi.mock("../lib/config", async (orig) => ({
  ...(await orig<typeof import("../lib/config")>()),
  getAuthConfig: async () => ({ authMode: "local", oauthProviders: ["github"], mailEnabled: false, passwordMinLength: 12, passwordRequireMixed: false }),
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

beforeEach(() => { localStorage.clear(); session.signOut(); api.signup.mockReset(); });

const fill = (pw = "longpassword1", confirm = pw) => {
  type("#name", " Ada ");
  type("#email", " ada@x.example ");
  type("#password", pw);
  type("#confirm", confirm);
};

describe("Signup", () => {
  it("shows the server's password policy and social buttons", async () => {
    await mount("/signup", "/signup", <Signup />);
    expect($<HTMLInputElement>("#password")!.placeholder).toBe("At least 12 characters");
    expect(host.textContent).toContain("GitHub");
  });

  it("refuses mismatched passwords without calling the server", async () => {
    await mount("/signup", "/signup", <Signup />);
    fill("abcdefghijkl", "abcdefghijkX");
    await submit();
    expect(err()).toBe("The passwords don't match.");
    expect(api.signup).not.toHaveBeenCalled();
  });

  it("signs in right away when the server returns a token, and goes to next", async () => {
    api.signup.mockResolvedValue({ accessToken: "tok" });
    await mount("/signup?next=/plan", "/signup", <Signup />);
    fill();
    await submit();
    expect(api.signup).toHaveBeenCalledWith("ada@x.example", "Ada", "longpassword1");
    expect(session.email).toBe("ada@x.example");
    expect(where()).toBe("/plan");
  });

  it("asks to check the email when verification is required", async () => {
    api.signup.mockResolvedValue({ message: "verify" });
    await mount("/signup?email=ada@x.example", "/signup", <Signup />);
    expect($<HTMLInputElement>("#email")!.value).toBe("ada@x.example");
    fill();
    await submit();
    expect(host.querySelector("h1")!.textContent).toBe("Check your email");
    expect(host.textContent).toContain("ada@x.example");
    expect(session.isLoggedIn).toBe(false);
  });

  it("shows the server's refusal, and a generic message for other errors", async () => {
    api.signup.mockRejectedValueOnce(new ApiError(409, "email already registered")).mockRejectedValueOnce(new TypeError("offline"));
    await mount("/signup", "/signup", <Signup />);
    fill();
    await submit();
    expect(err()).toBe("email already registered");
    await submit();
    expect(err()).toBe("Could not create the account.");
  });
});
