// @vitest-environment jsdom
// The checkout dialog of a first paid plan: billing country, the providers offered for it, and what the
// confirm button sends.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { BillingPreview, PaymentOption } from "../api/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = vi.hoisted(() => ({ paymentOptions: vi.fn() }));
vi.mock("../api/client", () => ({ api }));

const { QuoteDialog } = await import("./BillingQuote");

const opt = (name: string, displayName: string, over: Partial<PaymentOption> = {}): PaymentOption => ({
  name, displayName, methods: ["Card"], test: false, ...over,
});
const preview = (kind: BillingPreview["change"]["kind"] = "new", chargeMinor = 1900): BillingPreview => ({
  quote: { plan: 2, planName: "Pro", currency: "USD", period: "month", pricing: "fixed", monthlyMinor: 1900, listMinor: 1900, lines: [], amountMinor: 1900, computedAt: "" },
  change: { kind, effective: "now", chargeMinor, creditMinor: 0 },
  subscription: null,
});

let host: HTMLDivElement;
let root: Root;
const onConfirm = vi.fn();
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(p: BillingPreview, test = false) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<QuoteDialog preview={p} test={test} busy={false} onConfirm={onConfirm} onClose={() => {}} />));
  await flush();
}
const confirm = () => host.querySelector<HTMLButtonElement>(".btn-primary")!;
const country = () => host.querySelector<HTMLSelectElement>(".pay-chooser select")!;
function choose(sel: HTMLSelectElement, value: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(sel, value);
    sel.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

beforeEach(() => { api.paymentOptions.mockReset(); onConfirm.mockReset(); });
afterEach(() => { act(() => root.unmount()); host.remove(); });

describe("checkout provider choice", () => {
  it("pre-fills the country, offers its providers and sends the chosen one", async () => {
    api.paymentOptions.mockImplementation(async (c?: string) =>
      c === "US"
        ? { country: "US", options: [opt("paddle", "Paddle", { methods: ["Card", "PayPal"] })] }
        : { country: "IL", options: [opt("cardcom", "Cardcom", { methods: ["Card", "Bit"] }), opt("paypal", "PayPal", { test: true })] },
    );
    await mount(preview());
    expect(api.paymentOptions).toHaveBeenCalledWith(undefined);
    expect(country().value).toBe("IL");
    const radios = [...host.querySelectorAll<HTMLInputElement>("input[type=radio]")];
    expect(radios.map((r) => [r.value, r.checked])).toEqual([["cardcom", true], ["paypal", false]]);
    expect(host.querySelector(".pay-options")!.textContent).toMatch(/Cardcom\s+· Card, Bit/);
    expect(host.querySelector("h2 .pill"), "no test badge for a live provider").toBeNull();

    act(() => radios[1].click());
    await flush();
    expect(host.querySelector("h2 .pill")?.textContent, "PayPal is in test mode").toBe("Test payments");
    act(() => confirm().click());
    expect(onConfirm).toHaveBeenCalledWith({ billingCountry: "IL", provider: "paypal" });

    // another country reloads the options; one provider is named, not offered as a choice
    choose(country(), "US");
    await flush();
    expect(api.paymentOptions).toHaveBeenLastCalledWith("US");
    expect(host.querySelector("input[type=radio]")).toBeNull();
    expect(host.querySelector(".pay-chooser")!.textContent).toContain("Payment by Paddle · Card, PayPal");
    act(() => confirm().click());
    expect(onConfirm).toHaveBeenLastCalledWith({ billingCountry: "US", provider: "paddle" });
  });

  it("asks for a country when none is known and blocks paying until there is a provider", async () => {
    api.paymentOptions.mockImplementation(async (c?: string) => (c === "KP" ? { country: "KP", options: [] } : { country: "", options: [] }));
    await mount(preview());
    expect(country().value).toBe("");
    expect(host.textContent).toContain("Choose the country you are billed in.");
    expect(confirm().disabled).toBe(true);

    choose(country(), "KP");
    await flush();
    expect(host.querySelector(".err")?.textContent).toBe("Payments are not available for this billing country yet. Please contact support.");
    expect(confirm().disabled).toBe(true);
  });

  it("shows a failed load", async () => {
    api.paymentOptions.mockRejectedValue(new Error("network down"));
    await mount(preview());
    expect(host.querySelector(".err")?.textContent).toBe("network down");
    expect(confirm().disabled).toBe(true);
  });

  it("asks nothing when no payment is due (a free switch or an upgrade on the saved method)", async () => {
    await mount(preview("new", 0));
    expect(host.querySelector(".pay-chooser")).toBeNull();
    expect(api.paymentOptions).not.toHaveBeenCalled();
    act(() => confirm().click());
    expect(onConfirm).toHaveBeenCalledWith(undefined);
    act(() => root.unmount());
    host.remove();

    await mount(preview("upgrade", 500), true);
    expect(host.querySelector(".pay-chooser")).toBeNull();
    expect(host.querySelector("h2 .pill")?.textContent, "the catalog's test flag").toBe("Test payments");
    expect(confirm().disabled).toBe(false);
  });
});
