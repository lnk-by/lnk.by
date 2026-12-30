// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "../lib/session";
import { REFERRAL_KEY } from "../lib/referral";
import Join from "./Join";

const api = vi.hoisted(() => ({ describeReferralInvite: vi.fn() }));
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

beforeEach(() => { localStorage.clear(); session.signOut(); api.describeReferralInvite.mockReset(); });

describe("Join", () => {
  it("names the referrer, remembers the invite and signs up with the invited email", async () => {
    api.describeReferralInvite.mockResolvedValue({ referrer: "Ada", email: "b@x.example", expired: false });
    await mount("/join?invite=%20inv1%20", "/join", <Join />);
    expect(api.describeReferralInvite).toHaveBeenCalledWith("inv1");
    expect(host.querySelector("h1")!.textContent).toBe("Ada invites you to lnk.by");
    expect(localStorage.getItem(REFERRAL_KEY)).toContain("inv1");
    expect(host.querySelector("a")!.getAttribute("href")).toBe("/login?email=b%40x.example");
    await click("Create an account");
    expect(where()).toBe("/signup?email=b%40x.example");
  });

  it("still offers signup for an expired or invalid invitation", async () => {
    api.describeReferralInvite.mockResolvedValue({ referrer: "Ada", email: "", expired: true });
    await mount("/join?invite=old", "/join", <Join />);
    expect(err()).toBe("This invitation has expired. You can still sign up.");
    act(() => root.unmount()); host.remove();
    api.describeReferralInvite.mockRejectedValue(new Error("404"));
    await mount("/join?invite=bad", "/join", <Join />);
    expect(err()).toBe("This invitation link is not valid. You can still sign up.");
    expect(host.querySelector("h1")!.textContent).toBe("You're invited to lnk.by");
  });

  it("remembers a referral link code without calling the server", async () => {
    await mount("/join?ref=CODE7", "/join", <Join />);
    expect(api.describeReferralInvite).not.toHaveBeenCalled();
    expect(localStorage.getItem(REFERRAL_KEY)).toContain("CODE7");
    await click("Create an account");
    expect(where()).toBe("/signup");
  });

  it("says when the link carries nothing, and sends a signed-in visitor home", async () => {
    session.signIn("t", "a@x.example");
    await mount("/join", "/join", <Join />);
    expect(host.textContent).toContain("This link carries no invitation.");
    await click("Go to lnk.by");
    expect(where()).toBe("/");
  });
});
