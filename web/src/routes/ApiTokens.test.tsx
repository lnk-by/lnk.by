// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { APIToken, APITokenList } from "../api/types";
import { ConfirmProvider } from "../components/Confirm";
import { session } from "../lib/session";
import ApiTokens from "./ApiTokens";

const api = vi.hoisted(() => ({
  listOrganizations: vi.fn(),
  listAPITokens: vi.fn(),
  createAPIToken: vi.fn(),
  deleteAPIToken: vi.fn(),
  orgUsage: vi.fn(),
  referralTerms: vi.fn(),
}));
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
function type(sel: string, v: string) {
  const el = $<HTMLInputElement>(sel)!;
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, v);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const submit = async () => { act(() => { $("form")!.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); }); await flush(); };
const click = async (text: string, scope: ParentNode = host) => {
  const b = [...scope.querySelectorAll("button, a")].find((x) => x.textContent === text) as HTMLElement;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};
const err = () => $(".err")?.textContent ?? null;
const where = () => $("#where")?.textContent ?? null;
afterEach(() => { act(() => root.unmount()); host.remove(); });

const tok = (over: Partial<APIToken> = {}): APIToken => ({
  id: "t1", organizationId: "o1", customerId: "c1", email: "a@x.example", name: "CRM", prefix: "lnk_ab", createdAt: "2026-12-01T10:00:00Z", lastUsedAt: null, expiresAt: null, ...over,
});
const list = (over: Partial<APITokenList> = {}): APITokenList => ({ tokens: [tok()], used: 1, limit: 3, lifetimes: ["30d", "12h", "never"], ...over });
const open = () => mount("/api-tokens", "/api-tokens", <ConfirmProvider><ApiTokens /></ConfirmProvider>);
const rows = () => [...host.querySelectorAll("tbody tr")].map((r) => r.querySelector("strong")!.textContent);

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("t", "a@x.example");
  session.setActiveOrg("o1");
  Object.values(api).forEach((f) => f.mockReset());
  api.listOrganizations.mockResolvedValue([{ id: "o1", name: "Acme" }]);
  api.orgUsage.mockRejectedValue(new Error("no meters"));
  api.referralTerms.mockResolvedValue(null);
});

describe("ApiTokens", () => {
  it("asks a signed-out visitor to sign in", async () => {
    session.signOut();
    await open();
    expect(host.textContent).toContain("Sign in to continue");
    expect(api.listAPITokens).not.toHaveBeenCalled();
    await click("Sign in");
    expect(where()).toBe("/login");
  });

  it("lists tokens with the plan's lifetimes and usage", async () => {
    api.listAPITokens.mockResolvedValue(list({ tokens: [tok(), tok({ id: "t2", name: "Old", expiresAt: "2000-01-01T00:00:00Z", lastUsedAt: "2026-12-02T00:00:00Z" })], used: 2 }));
    await open();
    expect(rows()).toEqual(["CRM", "Old"]);
    expect(host.textContent).toContain("2 of 3");
    expect(host.textContent).toContain("expired");
    expect([...host.querySelectorAll("option")].map((o) => o.textContent)).toEqual(["30 days", "12 hours", "Never expires"]);
    expect(host.querySelector("thead")!.textContent).not.toContain("Member"); // one owner: no column
  });

  it("creates a token with the default lifetime and shows its secret once", async () => {
    api.listAPITokens.mockResolvedValue(list());
    api.createAPIToken.mockResolvedValue({ ...tok({ id: "t9", name: "Zapier" }), token: "lnk_secret" });
    await open();
    const btn = () => [...host.querySelectorAll("button")].find((b) => b.textContent === "Create token") as HTMLButtonElement;
    expect(btn().disabled).toBe(true); // no name yet
    type("input[type=text]", "  Zapier ");
    await submit();
    expect(api.createAPIToken).toHaveBeenCalledWith("Zapier", "30d");
    expect(host.querySelector(".token-secret")!.textContent).toBe("lnk_secret");
    expect(host.querySelector(".token-example")!.textContent).toContain("Bearer lnk_secret");
    expect(rows()).toEqual(["Zapier", "CRM"]);
    expect(host.textContent).toContain("2 of 3");
    expect(host.querySelector<HTMLInputElement>("input[type=text]")!.value).toBe("");
    await click("Done");
    expect(host.querySelector(".token-secret")).toBeNull();
  });

  it("shows a create failure", async () => {
    api.listAPITokens.mockResolvedValue(list());
    api.createAPIToken.mockRejectedValue(new ApiError(400, "name taken"));
    await open();
    type("input[type=text]", "CRM");
    await submit();
    expect(err()).toBe("name taken");
  });

  it("revokes a token only after confirming", async () => {
    api.listAPITokens.mockResolvedValue(list());
    api.deleteAPIToken.mockResolvedValue({});
    await open();
    await click("Revoke");
    const dialog = host.querySelector("[role=alertdialog]")!;
    expect(dialog.getAttribute("aria-label")).toBe("Revoke “CRM”?");
    await click("Cancel", dialog);
    expect(api.deleteAPIToken).not.toHaveBeenCalled();
    expect(rows()).toEqual(["CRM"]);
    await click("Revoke");
    await click("Revoke", host.querySelector("[role=alertdialog]")!);
    expect(api.deleteAPIToken).toHaveBeenCalledWith("t1");
    expect(host.textContent).toContain("No tokens yet — create one above.");
  });

  it("blocks creating at the plan's limit and explains a plan without API access", async () => {
    api.listAPITokens.mockResolvedValue(list({ used: 3 }));
    await open();
    expect(host.querySelector<HTMLInputElement>("input[type=text]")!.disabled).toBe(true);
    expect(host.textContent).toContain("Your plan's limit is reached");
    act(() => root.unmount()); host.remove();
    api.listAPITokens.mockResolvedValue(list({ tokens: [], used: 0, limit: 0 }));
    await open();
    expect(host.textContent).toContain("API access isn't included in your plan.");
    expect(host.querySelector("form")).toBeNull();
    expect(host.textContent).toContain("No tokens.");
  });

  it("shows a load failure and the owner column for an admin's mixed list", async () => {
    api.listAPITokens.mockRejectedValueOnce(new ApiError(403, "not a member"));
    await open();
    expect(err()).toBe("not a member");
    act(() => root.unmount()); host.remove();
    api.listAPITokens.mockResolvedValue(list({ tokens: [tok(), tok({ id: "t2", email: "b@x.example" })], limit: -1, used: 2 }));
    await open();
    expect(host.querySelector("thead")!.textContent).toContain("Member");
    expect(host.textContent).toContain("2 tokens");
  });
});
