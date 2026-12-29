// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import FakeCheckout from "./FakeCheckout";

const api = vi.hoisted(() => ({ fakeCheckout: vi.fn(), fakeCheckoutResult: vi.fn() }));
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

const payment = (over = {}) => ({ id: "p1", amountMinor: 1900, currency: "USD", status: "pending", quote: { planName: "Pro", period: "month" }, ...over });
const open = () => mount("/billing/fake/checkout/p1", "/billing/fake/checkout/:id", <FakeCheckout />);

beforeEach(() => Object.values(api).forEach((f) => f.mockReset()));

describe("FakeCheckout", () => {
  it("shows the quote and pays, returning where the server says", async () => {
    api.fakeCheckout.mockResolvedValue({ payment: payment(), test: true });
    api.fakeCheckoutResult.mockResolvedValue({ returnPath: "/plan?paid=1" });
    await open();
    expect(api.fakeCheckout).toHaveBeenCalledWith("p1");
    expect(host.textContent).toContain("Pro, monthly");
    expect($(".amount")!.textContent).toBe("$19.00");
    await click("Pay");
    expect(api.fakeCheckoutResult).toHaveBeenCalledWith("p1", true);
    expect(where()).toBe("/plan?paid=1");
  });

  it("declines, and shows a failure while keeping the buttons", async () => {
    api.fakeCheckout.mockResolvedValue({ payment: payment({ quote: { planName: "Pro", period: "year" } }), test: true });
    api.fakeCheckoutResult.mockRejectedValue(new ApiError(409, "already settled"));
    await open();
    expect(host.textContent).toContain("Pro, yearly");
    await click("Decline");
    expect(api.fakeCheckoutResult).toHaveBeenCalledWith("p1", false);
    expect(err()).toBe("already settled");
    expect([...host.querySelectorAll("button")].every((b) => !b.disabled)).toBe(true);
  });

  it("offers no buttons for a settled payment", async () => {
    api.fakeCheckout.mockResolvedValue({ payment: payment({ status: "succeeded" }), test: true });
    await open();
    expect(host.querySelector("button")).toBeNull();
    expect(host.textContent).toContain("This payment is already paid.");
    act(() => root.unmount()); host.remove();
    api.fakeCheckout.mockResolvedValue({ payment: payment({ status: "failed" }), test: true });
    await open();
    expect(host.textContent).toContain("This payment was declined.");
  });

  it("shows a load failure", async () => {
    api.fakeCheckout.mockRejectedValue(new ApiError(404, "no such payment"));
    await open();
    expect(err()).toBe("no such payment");
  });
});
