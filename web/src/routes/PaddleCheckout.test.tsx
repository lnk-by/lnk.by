// @vitest-environment jsdom
// Paddle's default payment link page: opens Paddle.js's checkout of ?_ptxn and returns to the plans page.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = vi.hoisted(() => ({ providerClientConfig: vi.fn() }));
vi.mock("../api/client", () => ({ api }));

const PaddleCheckout = (await import("./PaddleCheckout")).default;

function Where() {
  const l = useLocation();
  return <div id="where">{l.pathname + l.search}</div>;
}

// A stand-in for Paddle.js (window.Paddle); no script is loaded from Paddle's CDN.
type Cb = (e: { name?: string }) => void;
let paddle: { Environment: { set: ReturnType<typeof vi.fn> }; Initialize: ReturnType<typeof vi.fn>; Checkout: { open: ReturnType<typeof vi.fn> }; cb?: Cb };
function installPaddle() {
  paddle = {
    Environment: { set: vi.fn() },
    Initialize: vi.fn((o: { eventCallback: Cb }) => { paddle.cb = o.eventCallback; }),
    Checkout: { open: vi.fn() },
  };
  (window as unknown as { Paddle?: unknown }).Paddle = paddle;
}

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(path: string) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() =>
    root.render(
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route path="/billing/paddle/checkout" element={<PaddleCheckout />} />
          <Route path="*" element={<Where />} />
        </Routes>
      </MemoryRouter>,
    ),
  );
  await flush();
}
const where = () => host.querySelector("#where")?.textContent ?? null;

beforeEach(() => {
  api.providerClientConfig.mockReset();
  delete (window as unknown as { Paddle?: unknown }).Paddle;
});
afterEach(() => { act(() => root.unmount()); host.remove(); });

describe("PaddleCheckout", () => {
  it("opens the transaction's checkout in the sandbox and returns as paid", async () => {
    installPaddle();
    api.providerClientConfig.mockResolvedValue({ token: "test_tok", environment: "sandbox" });
    await mount("/billing/paddle/checkout?_ptxn=txn_01");
    expect(api.providerClientConfig).toHaveBeenCalledWith("paddle");
    expect(paddle.Environment.set).toHaveBeenCalledWith("sandbox");
    expect(paddle.Initialize).toHaveBeenCalledWith(expect.objectContaining({ token: "test_tok" }));
    expect(paddle.Checkout.open).toHaveBeenCalledWith({ transactionId: "txn_01" });
    expect(host.textContent).toContain("Opening the payment page…");

    act(() => paddle.cb!({ name: "checkout.completed" }));
    await flush();
    expect(where()).toBe("/plan?checkout=success");
  });

  it("returns as canceled when closed without paying; production needs no environment switch", async () => {
    installPaddle();
    api.providerClientConfig.mockResolvedValue({ token: "live_tok", environment: "production" });
    await mount("/billing/paddle/checkout?_ptxn=txn_02");
    expect(paddle.Environment.set).not.toHaveBeenCalled();
    act(() => paddle.cb!({ name: "checkout.loaded" }));
    await flush();
    expect(where()).toBeNull();
    act(() => paddle.cb!({ name: "checkout.closed" }));
    await flush();
    expect(where()).toBe("/plan?checkout=cancel");
  });

  it("says so when the link has no transaction", async () => {
    await mount("/billing/paddle/checkout");
    expect(host.querySelector(".err")?.textContent).toBe("This payment link is incomplete.");
    expect(api.providerClientConfig).not.toHaveBeenCalled();
    expect(host.querySelector("a")?.getAttribute("href")).toBe("/plan");
  });

  it("says so when the settings can't be loaded or Paddle.js doesn't load", async () => {
    api.providerClientConfig.mockRejectedValue(new Error("404"));
    await mount("/billing/paddle/checkout?_ptxn=txn_03");
    expect(host.querySelector(".err")?.textContent).toBe("Couldn't open the payment page. Please try again later.");
    act(() => root.unmount());
    host.remove();

    // no window.Paddle: the page adds Paddle's script; here it fails to load
    api.providerClientConfig.mockResolvedValue({ token: "t", environment: "sandbox" });
    await mount("/billing/paddle/checkout?_ptxn=txn_04");
    const script = document.head.querySelector<HTMLScriptElement>("script[src='https://cdn.paddle.com/paddle/v2/paddle.js']");
    expect(script).toBeTruthy();
    act(() => script!.onerror!(new Event("error")));
    await flush();
    expect(host.querySelector(".err")?.textContent).toBe("Couldn't open the payment page. Please try again later.");
    script!.remove();
  });
});
