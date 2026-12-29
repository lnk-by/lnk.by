// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import SuperadminAccept from "./SuperadminAccept";

const api = vi.hoisted(() => ({ describeSuperadminInvite: vi.fn(), acceptSuperadminInvite: vi.fn() }));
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
const click = async (text: string) => {
  const b = [...host.querySelectorAll("button, a")].find((x) => x.textContent === text) as HTMLElement;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};
const err = () => $(".err")?.textContent ?? null;
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

const open = () => mount("/superadmin-invite/s1", "/superadmin-invite/:token", <SuperadminAccept />);

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("SuperadminAccept", () => {
  it("routes a signed-out invitee through sign-in", async () => {
    api.describeSuperadminInvite.mockResolvedValue({ email: "root@x.example", expired: false });
    await open();
    expect(host.textContent).toContain("Invited as root@x.example.");
    await click("Sign in to accept");
    expect(where()).toBe("/login?next=%2Fsuperadmin-invite%2Fs1&email=root%40x.example");
  });

  it("accepts and opens the platform settings", async () => {
    session.signIn("t", "root@x.example");
    api.describeSuperadminInvite.mockResolvedValue({ email: "root@x.example", expired: false });
    api.acceptSuperadminInvite.mockResolvedValue({});
    await open();
    await click("Accept & become admin");
    expect(api.acceptSuperadminInvite).toHaveBeenCalledWith("s1");
    expect(where()).toBe("/admin/settings");
  });

  it("shows an accept failure and an expired invitation", async () => {
    session.signIn("t", "x@x.example");
    api.describeSuperadminInvite.mockResolvedValue({ email: "root@x.example", expired: false });
    api.acceptSuperadminInvite.mockRejectedValue(new ApiError(403, "wrong account"));
    await open();
    await click("Accept & become admin");
    expect(err()).toBe("wrong account");
    act(() => root.unmount()); host.remove();
    api.describeSuperadminInvite.mockResolvedValue({ email: "root@x.example", expired: true });
    await open();
    expect(err()).toBe("This invitation has expired — ask an admin to send a new one.");
  });

  it("reports an invalid link", async () => {
    api.describeSuperadminInvite.mockRejectedValue(new ApiError(404, "not found"));
    await open();
    expect(err()).toBe("not found");
    await click("Go to lnk.by");
    expect(where()).toBe("/");
  });
});
