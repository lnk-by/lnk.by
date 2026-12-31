// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { MonitoredHost, MonitoredHostsPage } from "../api/types";
import { ConfirmProvider } from "../components/Confirm";
import { session } from "../lib/session";
import Monitoring from "./Monitoring";

const api = vi.hoisted(() => ({
  listOrganizations: vi.fn(),
  monitoredHosts: vi.fn(),
  monitorHost: vi.fn(),
  unmonitorHost: vi.fn(),
  orgUsage: vi.fn(),
  referralTerms: vi.fn(),
}));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function open() {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<MemoryRouter><ConfirmProvider><Monitoring /></ConfirmProvider></MemoryRouter>));
  await flush();
}
afterEach(() => { act(() => root.unmount()); host.remove(); });
const click = async (text: string, scope: ParentNode = document) => {
  const b = [...scope.querySelectorAll("button")].find((x) => x.textContent === text) as HTMLButtonElement;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};
const row = (h: string) => host.querySelector(`[data-testid="host-${h}"]`)!;

const hostRow = (over: Partial<MonitoredHost>): MonitoredHost => ({ host: "a.test", coverage: "", slot: false, overQuota: false, links: 1, broken: 0, state: "unknown", ...over });
const page = (hosts: MonitoredHost[], over: Partial<MonitoredHostsPage["quota"]> = {}): MonitoredHostsPage => ({
  quota: { limit: 4, plan: 3, bonus: 1, used: 1, intervalMinutes: 15, slotFree: true, ...over },
  hosts,
});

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

describe("Monitoring", () => {
  it("asks a signed-out visitor to sign in", async () => {
    session.signOut();
    await open();
    expect(host.textContent).toContain("Sign in");
    expect(api.monitoredHosts).not.toHaveBeenCalled();
  });

  it("lists slots, gifts, stopped gifts and monitors a host", async () => {
    api.monitoredHosts.mockResolvedValue(page([
      hostRow({ host: "shop.test", coverage: "own", slot: true, state: "down", cause: "unreachable", links: 3, broken: 2, lastCheckedAt: new Date().toISOString() }),
      hostRow({ host: "gift.test", coverage: "gift", state: "up" }),
      hostRow({ host: "stopped.test", stopped: true }),
      hostRow({ host: "plain.test" }),
      hostRow({ host: "paused.test", slot: true, overQuota: true }),
    ]));
    await open();
    expect(host.querySelector("[data-testid=health-quota]")!.textContent).toContain("1 of 4 monitored hosts (🎁 1 bonus)");
    expect(host.textContent).toContain("every 15 min");
    expect(row("shop.test").textContent).toContain("🛑 Broken");
    expect(row("shop.test").textContent).toContain("2 broken");
    expect(row("gift.test").textContent).toContain("🎁 Monitored for free — on us");
    expect(row("stopped.test").textContent).toContain("Free monitoring stopped");
    expect(row("paused.test").textContent).toContain("Paused");
    api.monitorHost.mockResolvedValue(page([hostRow({ host: "plain.test", coverage: "own", slot: true })], { used: 2 }));
    await click("Monitor");
    expect(api.monitorHost).toHaveBeenCalled();
    expect(row("plain.test").textContent).toContain("Monitored");
  });

  it("stops monitoring after confirming and shows a refusal", async () => {
    api.monitoredHosts.mockResolvedValue(page([hostRow({ host: "shop.test", coverage: "own", slot: true })]));
    api.unmonitorHost.mockResolvedValue(undefined);
    await open();
    await click("Stop monitoring");
    await click("Stop monitoring", host.querySelector("[role=alertdialog]")!); // the confirmation
    expect(api.unmonitorHost).toHaveBeenCalledWith("shop.test");
    expect(api.monitoredHosts).toHaveBeenCalledTimes(2);

    api.monitoredHosts.mockResolvedValue(page([hostRow({ host: "plain.test" })], { limit: 0, plan: 0, bonus: 0, used: 0, slotFree: false }));
    act(() => root.unmount());
    host.remove();
    await open();
    expect(host.textContent).toContain("0 of 0 monitored hosts");
    expect([...host.querySelectorAll("button")].some((b) => b.textContent === "Monitor")).toBe(false);
  });

  it("reports a load error", async () => {
    api.monitoredHosts.mockRejectedValue(new Error("nope"));
    await open();
    expect(host.querySelector(".err")!.textContent).toBe("nope");
  });
});
