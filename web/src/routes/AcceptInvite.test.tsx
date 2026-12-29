// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import { session } from "../lib/session";
import AcceptInvite from "./AcceptInvite";

const api = vi.hoisted(() => ({ describeInvitation: vi.fn(), acceptInvitation: vi.fn() }));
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

const invite = (over = {}) => ({ organizationName: "Acme", role: "admin", email: "a@x.example", expired: false, ...over });
const open = () => mount("/invite/tk1", "/invite/:token", <AcceptInvite />);

beforeEach(() => { localStorage.clear(); session.signOut(); Object.values(api).forEach((f) => f.mockReset()); });

describe("AcceptInvite", () => {
  it("describes the invitation and sends a signed-out visitor to sign in with the invited email", async () => {
    api.describeInvitation.mockResolvedValue(invite());
    await open();
    expect(api.describeInvitation).toHaveBeenCalledWith("tk1");
    expect(host.querySelector(".sub")!.textContent).toBe("Join Acme as an admin. Invited as a@x.example.");
    await click("Sign in to accept");
    expect(where()).toBe("/login?next=%2Finvite%2Ftk1&email=a%40x.example");
    expect(api.acceptInvitation).not.toHaveBeenCalled();
  });

  it("accepts when signed in, switches to the organization and goes home", async () => {
    session.signIn("t", "a@x.example");
    api.describeInvitation.mockResolvedValue(invite({ role: "member", email: "" }));
    api.acceptInvitation.mockResolvedValue({ organizationId: "org9" });
    await open();
    expect(host.querySelector(".sub")!.textContent).toBe("Join Acme as a member.");
    await click("Accept invitation");
    expect(api.acceptInvitation).toHaveBeenCalledWith("tk1");
    expect(session.orgId).toBe("org9");
    expect(where()).toBe("/");
  });

  it("keeps the invitation on screen when accepting fails", async () => {
    session.signIn("t", "b@x.example");
    api.describeInvitation.mockResolvedValue(invite({ role: "viewer" }));
    api.acceptInvitation.mockRejectedValue(new ApiError(403, "invitation is for another email"));
    await open();
    expect(host.querySelector(".sub")!.textContent).toContain("Join Acme as viewer.");
    await click("Accept invitation");
    expect(err()).toBe("invitation is for another email");
    expect(host.querySelector("h1")!.textContent).toBe("You're invited");
    expect(session.orgId).toBeNull();
  });

  it("says when the invitation expired, without an accept button", async () => {
    api.describeInvitation.mockResolvedValue(invite({ expired: true }));
    await open();
    expect(err()).toBe("This invitation has expired — ask an admin to send a new one.");
    expect(host.querySelector("button")).toBeNull();
  });

  it("shows an invalid link's error with a way home", async () => {
    api.describeInvitation.mockRejectedValue(new ApiError(404, "invitation not found"));
    await open();
    expect(err()).toBe("invitation not found");
    await click("Go to lnk.by");
    expect(where()).toBe("/");
  });
});
