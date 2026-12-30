// @vitest-environment jsdom
// System settings → Payment providers: statuses, editing the geo rules, saving and discarding.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProviderRulesView, ProviderStatus } from "../api/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = vi.hoisted(() => ({ providerRules: vi.fn(), setProviderRules: vi.fn() }));
vi.mock("../api/client", () => ({ api }));

const { ProviderRulesEditor } = await import("./ProviderRulesEditor");

const prov = (name: string, displayName: string, over: Partial<ProviderStatus> = {}): ProviderStatus => ({
  name, displayName, methods: ["Card"], configured: false, test: false, default: false, note: "not configured", ...over,
});
const view = (over: Partial<ProviderRulesView> = {}): ProviderRulesView => ({
  rules: [{ country: "IL", providers: ["cardcom", "paypal"] }],
  default: ["paddle"],
  providers: [
    prov("cardcom", "Cardcom", { methods: ["Card", "Bit"] }),
    prov("fake", "Test payments", { configured: true, test: true, default: true, note: undefined }),
    prov("paddle", "Paddle"),
    prov("paypal", "PayPal", { configured: true, note: undefined }),
    prov("tranzila", "Tranzila", { note: "not built into this server" }),
  ],
  live: false,
  ...over,
});

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount() {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<ProviderRulesEditor />));
  await flush();
}
const btn = (label: string) =>
  [...host.querySelectorAll("button")].find((b) => b.textContent === label || b.getAttribute("aria-label") === label) as HTMLButtonElement | undefined;
const buttons = (label: string) => [...host.querySelectorAll("button")].filter((b) => b.getAttribute("aria-label") === label);
const click = async (el: Element | undefined) => {
  expect(el).toBeTruthy();
  act(() => (el as HTMLElement).click());
  await flush();
};
function choose(sel: HTMLSelectElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(sel, value);
    sel.dispatchEvent(new Event("change", { bubbles: true }));
  });
}
const tables = () => host.querySelectorAll("table");
const ruleRows = () => [...tables()[1].querySelectorAll("tbody tr")];

beforeEach(() => Object.values(api).forEach((f) => f.mockReset()));
afterEach(() => { act(() => root.unmount()); host.remove(); });

describe("ProviderRulesEditor", () => {
  it("lists every provider with its status, methods and the default", async () => {
    api.providerRules.mockResolvedValue(view());
    await mount();
    const rows = [...tables()[0].querySelectorAll("tbody tr")].map((r) => [...r.querySelectorAll("td")].map((c) => c.textContent));
    expect(rows).toEqual([
      ["Cardcom cardcom", "not configured", "Card, Bit"],
      ["Test payments fakedefault", "configured · test payments", "Card"],
      ["Paddle paddle", "not configured", "Card"],
      ["PayPal paypal", "configured · live", "Card"],
      ["Tranzila tranzila", "not built into this server", "Card"],
    ]);
    // the rules: Israel → 1. Cardcom ⚠ (not configured), 2. PayPal; everyone else → Paddle ⚠
    expect(ruleRows()[0].textContent).toContain("1. Cardcom ⚠");
    expect(ruleRows()[0].textContent).toContain("2. PayPal");
    expect(ruleRows()[1].textContent).toContain("Everyone else");
    expect(ruleRows()[1].textContent).toContain("1. Paddle ⚠");
    expect(btn("Save")!.disabled).toBe(true);
    expect(btn("Discard changes")).toBeUndefined();
  });

  it("reorders, removes and adds providers, then saves the edited rules", async () => {
    api.providerRules.mockResolvedValue(view());
    api.setProviderRules.mockImplementation(async (rules, defaults) => view({ rules, default: defaults }));
    await mount();
    // move PayPal above Cardcom in the Israel rule
    await click(buttons("Move up")[0]);
    expect(ruleRows()[0].textContent).toMatch(/1\. PayPal.*2\. Cardcom/);
    // add Tranzila to Israel, remove Paddle from the default list, add the test provider there
    const addIL = ruleRows()[0].querySelector<HTMLSelectElement>("select[aria-label='Add a provider']")!;
    expect([...addIL.options].map((o) => o.value)).toEqual(["", "fake", "paddle", "tranzila"]);
    choose(addIL, "tranzila");
    await flush();
    await click(ruleRows()[1].querySelector("button[aria-label='Remove']")!);
    expect(ruleRows()[1].textContent).toContain("No providers");
    choose(ruleRows()[1].querySelector<HTMLSelectElement>("select[aria-label='Add a provider']")!, "fake");
    await flush();
    expect(btn("Save")!.disabled).toBe(false);

    await click(btn("Save"));
    expect(api.setProviderRules).toHaveBeenCalledWith([{ country: "IL", providers: ["paypal", "cardcom", "tranzila"] }], ["fake"]);
    expect(host.querySelector(".ok-note")?.textContent).toBe("Payment provider rules saved.");
    expect(btn("Save")!.disabled).toBe(true);
  });

  it("adds and removes a country rule; discarding restores what was loaded", async () => {
    api.providerRules.mockResolvedValue(view());
    await mount();
    await click(btn("+ Add rule"));
    expect(ruleRows()).toHaveLength(3);
    const country = ruleRows()[1].querySelector<HTMLSelectElement>("select:not([aria-label])")!;
    expect(country.value).toBe("");
    choose(country, "DE");
    await flush();
    expect(ruleRows()[1].querySelector<HTMLSelectElement>("select:not([aria-label])")!.value).toBe("DE");
    await click(buttons("Remove rule")[0]); // Israel
    expect(ruleRows()).toHaveLength(2);
    expect(ruleRows()[0].querySelector<HTMLSelectElement>("select:not([aria-label])")!.value).toBe("DE");

    await click(btn("Discard changes"));
    expect(ruleRows()).toHaveLength(2);
    expect(ruleRows()[0].querySelector<HTMLSelectElement>("select:not([aria-label])")!.value).toBe("IL");
    expect(btn("Save")!.disabled).toBe(true);
  });

  it("shows the server's refusal and keeps the edits", async () => {
    api.providerRules.mockResolvedValue(view());
    api.setProviderRules.mockRejectedValue(new Error("IL: choose at least one payment provider"));
    await mount();
    for (const b of ruleRows()[0].querySelectorAll("button[aria-label='Remove']")) await click(b);
    await click(btn("Save"));
    expect(host.querySelector(".err")?.textContent).toBe("IL: choose at least one payment provider");
    expect(ruleRows()[0].textContent).toContain("No providers");
    expect(btn("Save")!.disabled).toBe(false);
  });

  it("reports a failed load, and a live deployment without any configured provider", async () => {
    api.providerRules.mockRejectedValue(new Error("forbidden"));
    await mount();
    expect(host.querySelector(".err")?.textContent).toBe("forbidden");
    act(() => root.unmount());
    host.remove();

    api.providerRules.mockResolvedValue(
      view({ live: true, providers: [prov("fake", "Test payments", { test: true, note: "off when BILLING_LIVE=true" }), prov("paddle", "Paddle")] }),
    );
    await mount();
    expect(tables()[0].textContent).toContain("off on a live deployment");
    expect(host.textContent).toContain("Billing is live but no payment provider is configured.");
  });
});
