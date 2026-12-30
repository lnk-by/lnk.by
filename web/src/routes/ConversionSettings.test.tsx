// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { ConversionKey, ConversionSettingsView } from "../api/types";
import { ConfirmProvider } from "../components/Confirm";
import { session } from "../lib/session";
import ConversionSettings, { parseOrigins, scriptSnippet } from "./ConversionSettings";

const api = vi.hoisted(() => ({
  listOrganizations: vi.fn(),
  getConversionSettings: vi.fn(),
  setConversionSettings: vi.fn(),
  listConversionKeys: vi.fn(),
  createConversionKey: vi.fn(),
  updateConversionKey: vi.fn(),
  rotateConversionKey: vi.fn(),
  revokeConversionKey: vi.fn(),
}));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | undefined;
let root: Root | undefined;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function open() {
  const h = document.createElement("div");
  document.body.appendChild(h);
  host = h;
  const r = createRoot(h);
  root = r;
  act(() => r.render(
    <MemoryRouter initialEntries={["/settings/conversions"]}>
      <ConfirmProvider><Routes><Route path="/settings/conversions" element={<ConversionSettings />} /></Routes></ConfirmProvider>
    </MemoryRouter>,
  ));
  await flush();
}
afterEach(() => {
  if (root) act(() => root!.unmount());
  host?.remove();
  root = undefined;
  host = undefined;
});

const byLabel = <T extends HTMLElement>(label: string, scope: ParentNode = host!) => scope.querySelector<T>(`[aria-label="${label}"]`)!;
function setValue(el: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, v: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  act(() => {
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, v);
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
  });
}
const submit = async (form: HTMLFormElement) => { act(() => { form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })); }); await flush(); };
const click = async (text: string, scope: ParentNode = host!) => {
  const b = [...scope.querySelectorAll("button, a")].find((x) => x.textContent === text) as HTMLElement;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};

const view = (over: Partial<ConversionSettingsView> = {}): ConversionSettingsView => ({
  enabled: false, model: "last", windowDays: 90, available: true, limit: 1000, used: 12, month: "2026-12", ...over,
});
const key = (over: Partial<ConversionKey> = {}): ConversionKey => ({
  id: "k1", name: "Shop", key: "lnkpk_abc", allowedOrigins: ["https://shop.test"], createdAt: "2026-12-01T10:00:00Z", ...over,
});

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("t", "a@x.example");
  session.setActiveOrg("o1");
  Object.values(api).forEach((f) => f.mockReset());
  api.listOrganizations.mockResolvedValue([{ id: "o1", name: "Acme" }]);
});

describe("ConversionSettings helpers", () => {
  it("parses origins and builds the snippet", () => {
    expect(parseOrigins(" https://a.test\nhttps://b.test, https://c.test \n\n")).toEqual(["https://a.test", "https://b.test", "https://c.test"]);
    expect(scriptSnippet("https://api.test", "lnkpk_1", 30)).toBe('<script src="https://api.test/lnkby.js" data-key="lnkpk_1" data-days="30" async></script>');
  });
});

describe("ConversionSettings", () => {
  it("asks a signed-out visitor to sign in", async () => {
    session.signOut();
    await open();
    expect(host!.textContent).toContain("Sign in to continue");
    expect(api.getConversionSettings).not.toHaveBeenCalled();
  });

  it("an admin saves the default, the model and the window", async () => {
    api.getConversionSettings.mockResolvedValue(view());
    api.listConversionKeys.mockResolvedValue([key()]);
    api.setConversionSettings.mockResolvedValue(view({ enabled: true, model: "first", windowDays: 30 }));
    await open();
    expect(host!.querySelector("[data-testid=conv-usage]")!.textContent).toBe("12 of 1,000 conversions this month");
    setValue(byLabel<HTMLSelectElement>("Track new and inheriting links"), "on");
    setValue(byLabel<HTMLSelectElement>("Credit a conversion to"), "first");
    setValue(byLabel<HTMLInputElement>("Attribution window, days"), "30");
    await submit(byLabel<HTMLFormElement>("Attribution"));
    expect(api.setConversionSettings).toHaveBeenCalledWith("o1", { enabled: true, model: "first", windowDays: 30 });
    expect(host!.textContent).toContain("Saved.");
    // the snippet carries the active key and the window
    expect(host!.querySelector("[data-testid=conv-snippet]")!.textContent).toContain('data-key="lnkpk_abc" data-days="30"');
    expect(host!.querySelector("[data-testid=conv-curl]")!.textContent).toContain("/track/sale");
  });

  it("refuses a window outside 1..365 without calling the API", async () => {
    api.getConversionSettings.mockResolvedValue(view());
    api.listConversionKeys.mockResolvedValue([]);
    await open();
    setValue(byLabel<HTMLInputElement>("Attribution window, days"), "400");
    await submit(byLabel<HTMLFormElement>("Attribution"));
    expect(api.setConversionSettings).not.toHaveBeenCalled();
    expect(host!.querySelector(".err")!.textContent).toBe("The attribution window must be 1 to 365 days.");
  });

  it("a member sees the settings read-only and no keys", async () => {
    api.getConversionSettings.mockResolvedValue(view({ enabled: true }));
    api.listConversionKeys.mockRejectedValue(new ApiError(403, "admins only"));
    await open();
    expect(byLabel<HTMLSelectElement>("Credit a conversion to").disabled).toBe(true);
    expect(host!.textContent).toContain("Only organization admins can change these settings.");
    expect(host!.textContent).not.toContain("Publishable keys");
    expect(host!.querySelector(".err")).toBeNull();
  });

  it("without the plan: says so, and can't turn tracking or keys on", async () => {
    api.getConversionSettings.mockResolvedValue(view({ available: false, limit: 0, used: 0 }));
    api.listConversionKeys.mockResolvedValue([]);
    await open();
    expect(host!.textContent).toContain("Conversion tracking isn't included in your plan.");
    expect(byLabel<HTMLSelectElement>("Track new and inheriting links").disabled).toBe(true);
    expect(host!.querySelector('[aria-label="New key"]')).toBeNull();
    expect(host!.querySelector("[data-testid=conv-snippet]")).toBeNull();
  });

  it("creates, edits, rotates and revokes keys", async () => {
    api.getConversionSettings.mockResolvedValue(view());
    api.listConversionKeys.mockResolvedValue([]);
    await open();
    expect(host!.textContent).toContain("No keys yet.");
    // no origin: refused locally
    await submit(byLabel<HTMLFormElement>("New key"));
    expect(api.createConversionKey).not.toHaveBeenCalled();
    expect(host!.querySelector(".err")!.textContent).toContain("Add at least one allowed origin");

    api.createConversionKey.mockResolvedValue(key());
    setValue(byLabel<HTMLInputElement>("Key name", byLabel("New key")), "Shop");
    setValue(byLabel<HTMLInputElement>("Allowed origins", byLabel("New key")), "https://shop.test, https://www.shop.test");
    await submit(byLabel<HTMLFormElement>("New key"));
    expect(api.createConversionKey).toHaveBeenCalledWith("o1", { name: "Shop", allowedOrigins: ["https://shop.test", "https://www.shop.test"] });
    expect(host!.querySelector("tbody")!.textContent).toContain("lnkpk_abc");

    api.updateConversionKey.mockResolvedValue(key({ allowedOrigins: ["https://new.test"] }));
    await click("Edit");
    setValue(byLabel<HTMLTextAreaElement>("Allowed origins", byLabel("Edit key")), "https://new.test");
    await submit(byLabel<HTMLFormElement>("Edit key"));
    expect(api.updateConversionKey).toHaveBeenCalledWith("o1", "k1", { name: "Shop", allowedOrigins: ["https://new.test"] });
    expect(host!.querySelector("tbody")!.textContent).toContain("https://new.test");

    api.rotateConversionKey.mockResolvedValue(key({ id: "k2", key: "lnkpk_new" }));
    api.listConversionKeys.mockResolvedValue([key({ id: "k2", key: "lnkpk_new" }), key({ expiresAt: "2099-01-01T00:00:00Z" })]);
    await click("Rotate");
    await click("Rotate", host!.querySelector("[role=alertdialog]")!);
    expect(api.rotateConversionKey).toHaveBeenCalledWith("o1", "k1");
    expect(host!.querySelector("tbody")!.textContent).toContain("lnkpk_new");
    expect(host!.querySelector("tbody")!.textContent).toContain("Works until");
    expect(host!.querySelector("[data-testid=conv-snippet]")!.textContent).toContain("lnkpk_new");

    api.revokeConversionKey.mockResolvedValue({});
    api.listConversionKeys.mockResolvedValue([key({ id: "k2", key: "lnkpk_new", revokedAt: "2026-12-30T10:00:00Z" })]);
    const row = host!.querySelector('[data-key-id="k2"]')!;
    await click("Revoke", row);
    await click("Revoke", host!.querySelector("[role=alertdialog]")!);
    expect(api.revokeConversionKey).toHaveBeenCalledWith("o1", "k2");
    expect(host!.querySelector("tbody")!.textContent).toContain("Revoked");
  });

  it("shows what the server refused, and keeps the form", async () => {
    api.getConversionSettings.mockResolvedValue(view());
    api.listConversionKeys.mockResolvedValue([key()]);
    await open();
    const err = () => host!.querySelector(".err")?.textContent;

    api.setConversionSettings.mockRejectedValue(new ApiError(403, "conversion tracking is not included in this organization's plan"));
    setValue(byLabel<HTMLSelectElement>("Track new and inheriting links"), "on");
    await submit(byLabel<HTMLFormElement>("Attribution"));
    expect(err()).toBe("conversion tracking is not included in this organization's plan");
    expect(host!.textContent).not.toContain("Saved.");
    expect(byLabel<HTMLSelectElement>("Track new and inheriting links").value).toBe("on");

    api.createConversionKey.mockRejectedValue(new ApiError(403, "at most 10 publishable keys; revoke one first"));
    setValue(byLabel<HTMLInputElement>("Allowed origins", byLabel("New key")), "https://shop.test");
    await submit(byLabel<HTMLFormElement>("New key"));
    expect(err()).toBe("at most 10 publishable keys; revoke one first");
    expect(byLabel<HTMLInputElement>("Allowed origins", byLabel("New key")).value).toBe("https://shop.test");

    api.updateConversionKey.mockRejectedValue(new ApiError(400, '"x" is not an origin'));
    await click("Edit");
    await submit(byLabel<HTMLFormElement>("Edit key"));
    expect(err()).toBe('"x" is not an origin');
    expect(byLabel("Edit key")).not.toBeNull(); // still open for correcting
    await click("Cancel", byLabel("Edit key"));
    expect(host!.querySelector('[aria-label="Edit key"]')).toBeNull();

    api.rotateConversionKey.mockRejectedValue(new ApiError(404, "publishable key k1"));
    await click("Rotate");
    await click("Rotate", host!.querySelector("[role=alertdialog]")!);
    expect(err()).toBe("publishable key k1");

    api.revokeConversionKey.mockRejectedValue(new Error("network down"));
    await click("Revoke", host!.querySelector('[data-key-id="k1"]')!);
    await click("Revoke", host!.querySelector("[role=alertdialog]")!);
    expect(err()).toBe("network down");
    expect(host!.querySelector("tbody")!.textContent).toContain("Active");
  });

  it("a cancelled rotate or revoke does nothing", async () => {
    api.getConversionSettings.mockResolvedValue(view());
    api.listConversionKeys.mockResolvedValue([key()]);
    await open();
    await click("Rotate");
    await click("Cancel", host!.querySelector("[role=alertdialog]")!);
    await click("Revoke");
    await click("Cancel", host!.querySelector("[role=alertdialog]")!);
    expect(api.rotateConversionKey).not.toHaveBeenCalled();
    expect(api.revokeConversionKey).not.toHaveBeenCalled();
  });

  it("an unlimited plan, and keys past their grace period", async () => {
    api.getConversionSettings.mockResolvedValue(view({ limit: -1, used: 3 }));
    api.listConversionKeys.mockResolvedValue([
      key({ id: "old", key: "lnkpk_old", expiresAt: "2026-01-01T00:00:00Z", lastUsedAt: "2025-12-31T23:00:00Z" }),
    ]);
    await open();
    expect(host!.querySelector("[data-testid=conv-usage]")!.textContent).toBe("3 conversions this month · unlimited");
    const row = host!.querySelector('[data-key-id="old"]')!;
    expect(row.textContent).toContain("Expired");
    expect(row.querySelectorAll("button")).toHaveLength(0); // nothing left to do with it
    // no active key: the snippet shows a placeholder
    expect(host!.querySelector("[data-testid=conv-snippet]")!.textContent).toContain('data-key="lnkpk_…"');
  });

  it("shows a load failure", async () => {
    api.getConversionSettings.mockRejectedValue(new Error("boom"));
    await open();
    expect(host!.querySelector(".err")!.textContent).toBe("boom");
  });
});
