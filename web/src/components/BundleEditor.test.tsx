// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import type { EntitlementBundle, Entitlements } from "../api/types";
import { BundleEditor } from "./BundleEditor";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | null = null;
let root: Root | null = null;
afterEach(() => { act(() => root?.unmount()); host?.remove(); host = null; root = null; });

const effective = {
  maxShortURLs: 1300, bonus: { maxShortURLs: 300 }, customKeys: true, bonusFlags: ["customKeys"], smartRouting: false,
  maxCampaigns: -1, maxTtlSeconds: 0, apiTokenTtls: "24h,30d", statsLevel: 2,
} as unknown as Entitlements;

async function render(bundle: Partial<EntitlementBundle> | Error, save = vi.fn().mockResolvedValue({ ok: 1 })) {
  const onClose = vi.fn();
  const onSaved = vi.fn();
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  const load = () => (bundle instanceof Error ? Promise.reject(bundle) : Promise.resolve(bundle as EntitlementBundle));
  await act(async () => { root!.render(<BundleEditor title="Org override" subtitle="Acme" effective={effective} load={load} save={save} onClose={onClose} onSaved={onSaved} />); });
  return { save, onClose, onSaved };
}

const row = (label: string) => [...host!.querySelectorAll(".bundle-row")].find((r) => r.querySelector(".bundle-name span")!.textContent === label)!;
const ctl = (label: string) => row(label).querySelector(".bundle-ctl")!;
const toggle = (label: string) => act(() => (row(label).querySelector(".bundle-name input") as HTMLInputElement).click());
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text)!;
function setValue(el: HTMLInputElement | HTMLSelectElement, value: string) {
  Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
  act(() => { el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true })); });
}

it("shows what inherited rows resolve to, bonus and unlimited included", async () => {
  await render({});
  expect(ctl("Max short URLs").textContent).toBe("inherits · now 🎁 1,000 + 300 bonus");
  expect(ctl("Custom short codes").textContent).toBe("inherits · now 🎁 allowed (bonus)");
  expect(ctl("Smart routing").textContent).toBe("inherits · now denied");
  expect(ctl("Max campaigns").textContent).toBe("inherits · now unlimited");
  expect(ctl("Max link lifetime, seconds").textContent).toBe("inherits · now unlimited");
  expect(ctl("API token lifetimes").textContent).toBe("inherits · now 24h,30d");
  expect(ctl("Stats depth (0–3)").textContent).toBe("inherits · now 2");
  expect(ctl("Max routers").textContent).toBe("inherits");
});

it("overrides rows starting from the effective value, edits them and saves the bundle", async () => {
  const { save, onSaved, onClose } = await render({ maxRouters: 5 } as Partial<EntitlementBundle>);
  toggle("Stats depth (0–3)");
  const num = ctl("Stats depth (0–3)").querySelector("input")!;
  expect(num.value).toBe("2");
  setValue(num, "3");
  toggle("Smart routing");
  setValue(ctl("Smart routing").querySelector("select")!, "no");
  toggle("API token lifetimes");
  expect(ctl("API token lifetimes").querySelector("input")!.value).toBe("24h,30d");
  setValue(ctl("API token lifetimes").querySelector("input")!, "never");
  toggle("Max routers"); // back to inherit
  // "∞" pins the field's unlimited sentinel; unticking returns to a number
  const unl = () => ctl("Max short URLs").querySelector(".bundle-unl input") as HTMLInputElement;
  toggle("Max short URLs");
  act(() => unl().click());
  expect((ctl("Max short URLs").querySelector("input[type=number]") as HTMLInputElement).value).toBe("-1");
  act(() => unl().click());
  expect((ctl("Max short URLs").querySelector("input[type=number]") as HTMLInputElement).value).toBe("1300");
  await act(async () => btn("Apply").click());
  expect(save).toHaveBeenCalledWith({ maxRouters: null, statsLevel: 3, smartRouting: false, apiTokenTtls: "never", maxShortURLs: 1300 });
  expect(onSaved).toHaveBeenCalledWith({ ok: 1 });
  expect(onClose).toHaveBeenCalled();
});

it("keeps the dialog open with the error when saving fails", async () => {
  const { onClose } = await render({}, vi.fn().mockRejectedValue(new Error("forbidden")));
  await act(async () => btn("Apply").click());
  expect(host!.querySelector(".form-error")!.textContent).toBe("forbidden");
  expect(onClose).not.toHaveBeenCalled();
  expect(btn("Apply").disabled).toBe(false);
});

it("shows a load error and can't apply", async () => {
  await render(new Error("no access"));
  expect(host!.querySelector(".empty")!.textContent).toBe("no access");
  expect(btn("Apply").disabled).toBe(true);
});

it("closes on Escape, Cancel and a click on the overlay only", async () => {
  const { onClose } = await render({});
  act(() => { window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" })); });
  act(() => btn("Cancel").click());
  const modal = host!.querySelector(".modal")!;
  act(() => { modal.dispatchEvent(new MouseEvent("mousedown", { bubbles: true })); modal.dispatchEvent(new MouseEvent("click", { bubbles: true })); });
  expect(onClose).toHaveBeenCalledTimes(2);
  const overlay = host!.querySelector(".modal-overlay")!;
  act(() => { overlay.dispatchEvent(new MouseEvent("mousedown", { bubbles: true })); overlay.dispatchEvent(new MouseEvent("click", { bubbles: true })); });
  expect(onClose).toHaveBeenCalledTimes(3);
});
