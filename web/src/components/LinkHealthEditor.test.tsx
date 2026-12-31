// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { CoverageInfo, LinkHealth } from "../api/types";
import { session } from "../lib/session";
import { LinkHealthEditor, MonitorOnCreate, type CreateMonitoring } from "./LinkHealthEditor";

const api = vi.hoisted(() => ({
  linkHealth: vi.fn(),
  setLinkHealth: vi.fn(),
  monitoringCoverage: vi.fn(),
  orgUsage: vi.fn(),
  referralTerms: vi.fn(),
  listOrganizations: vi.fn(),
}));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(el: React.ReactElement) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root.render(<MemoryRouter>{el}</MemoryRouter>));
  await flush();
}
afterEach(() => { act(() => root.unmount()); host.remove(); vi.useRealTimers(); });
const $ = <T extends Element = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === text) as HTMLButtonElement;
function type(el: HTMLInputElement, v: string) {
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, v);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

const info = (over: Partial<CoverageInfo> = {}): CoverageInfo => ({
  host: "shop.test", monitorable: true, coverage: "", entitled: true,
  quota: { limit: 3, plan: 3, bonus: 0, used: 1, intervalMinutes: 15, slotFree: true }, ...over,
});
const health = (over: Partial<LinkHealth> = {}, cov: Partial<CoverageInfo> = {}): LinkHealth => ({
  key: "sale",
  settings: { backups: [], unavailablePage: false },
  status: { monitored: false, coverage: "", status: "unknown", host: "shop.test" },
  coverageInfo: info(cov),
  ...over,
});

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("t", "a@x.example");
  session.setActiveOrg("o1");
  Object.values(api).forEach((f) => f.mockReset());
  api.orgUsage.mockRejectedValue(new Error("no meters"));
  api.referralTerms.mockResolvedValue(null);
  api.listOrganizations.mockResolvedValue([{ id: "o1", name: "Acme" }]);
});

describe("LinkHealthEditor", () => {
  it("takes a slot and saves backups", async () => {
    api.linkHealth.mockResolvedValue(health());
    api.setLinkHealth.mockResolvedValue(health({ settings: { backups: ["https://b.test/"], unavailablePage: true }, status: { monitored: true, coverage: "own", status: "unknown", host: "shop.test" } }, { coverage: "own" }));
    await mount(<LinkHealthEditor linkKey="sale" target="https://shop.test/sale" />);
    expect(host.textContent).toContain("Monitor shop.test and alert me when this link breaks");
    expect(button("Save monitoring").disabled).toBe(true);
    const box = $<HTMLInputElement>(".lp-check input")!;
    act(() => box.click());
    act(() => button("+ Add backup URL").click());
    type($<HTMLInputElement>("input[type=url]")!, "ftp://nope");
    expect(host.textContent).toContain("A backup must be a web address");
    expect(button("Save monitoring").disabled).toBe(true);
    type($<HTMLInputElement>("input[type=url]")!, " https://b.test/ ");
    const boxes = host.querySelectorAll<HTMLInputElement>(".lp-check input");
    const pageBox = boxes[boxes.length - 1];
    act(() => pageBox.click());
    act(() => button("Save monitoring").click());
    await flush();
    expect(api.setLinkHealth).toHaveBeenCalledWith("sale", { monitor: true, backups: ["https://b.test/"], unavailablePage: true });
    expect(host.textContent).toContain("shop.test is monitored");
    expect(host.textContent).toContain("Saved");
  });

  it("shows free monitoring as a gift and a broken link's failover", async () => {
    api.linkHealth.mockResolvedValue(health({
      settings: { backups: ["https://b.test/"], unavailablePage: false },
      status: { monitored: true, coverage: "gift", status: "down", cause: "gone", lastStatus: 404, failover: "https://b.test/", host: "shop.test" },
    }, { coverage: "gift" }));
    await mount(<LinkHealthEditor linkKey="sale" target="https://shop.test/sale" />);
    expect($("[data-testid=lh-coverage]")!.textContent).toContain("🎁");
    expect(host.textContent).toContain("shop.test is monitored for free — on us");
    expect($("[data-testid=lh-status]")!.textContent).toContain("Broken — The page no longer exists (HTTP 404)");
    expect(host.textContent).toContain("Visitors go to https://b.test/");
  });

  it("offers upgrade or invite when every slot is taken, and nothing for a page", async () => {
    api.linkHealth.mockResolvedValue(health({}, { quota: { limit: 3, plan: 3, bonus: 0, used: 3, intervalMinutes: 15, slotFree: false } }));
    await mount(<LinkHealthEditor linkKey="sale" target="https://shop.test/sale" />);
    expect(host.textContent).toContain("Every monitored host of your plan is taken");
    act(() => root.unmount());
    host.remove();
    api.linkHealth.mockResolvedValue(health({}, { monitorable: false, host: "" }));
    await mount(<LinkHealthEditor linkKey="page" target="" />);
    expect($("[data-testid=link-health]")).toBeNull();
  });

  it("reports a load error and a save refusal", async () => {
    api.linkHealth.mockRejectedValue(new Error("boom"));
    await mount(<LinkHealthEditor linkKey="sale" target="https://shop.test/sale" />);
    expect($(".err")!.textContent).toBe("boom");
    act(() => root.unmount());
    host.remove();
    api.linkHealth.mockResolvedValue(health());
    api.setLinkHealth.mockRejectedValue(new Error("forbidden: monitored host quota of 3 reached for plan 1"));
    await mount(<LinkHealthEditor linkKey="sale" target="https://shop.test/sale" />);
    act(() => $<HTMLInputElement>(".lp-check input")!.click());
    act(() => button("Save monitoring").click());
    await flush();
    expect($(".err")!.textContent).toContain("quota of 3");
  });
});

describe("MonitorOnCreate", () => {
  it("looks the host up and offers the checkbox", async () => {
    api.monitoringCoverage.mockResolvedValue(info());
    let value: CreateMonitoring | null = null;
    const onChange = vi.fn((v: CreateMonitoring | null) => { value = v; });
    await mount(<MonitorOnCreate target="https://shop.test/x" value={null} onChange={onChange} />);
    await act(async () => { await new Promise((r) => setTimeout(r, 450)); });
    expect(api.monitoringCoverage).toHaveBeenCalledWith("https://shop.test/x");
    const box = $<HTMLInputElement>("[data-testid=lh-create] input")!;
    act(() => box.click());
    expect(value).toEqual({ host: "shop.test", monitor: true });
  });

  it("tells about free monitoring and the Free plan, and ignores non-URLs", async () => {
    api.monitoringCoverage.mockResolvedValue(info({ coverage: "house" }));
    await mount(<MonitorOnCreate target="https://shop.test/x" value={null} onChange={() => {}} />);
    await act(async () => { await new Promise((r) => setTimeout(r, 450)); });
    expect($("[data-testid=lh-create]")!.textContent).toContain("🎁 shop.test is monitored for free — on us");
    act(() => root.unmount());
    host.remove();
    api.monitoringCoverage.mockResolvedValue(info({ entitled: false, quota: { limit: 0, plan: 0, bonus: 0, used: 0, intervalMinutes: 60, slotFree: false } }));
    await mount(<MonitorOnCreate target="https://shop.test/x" value={null} onChange={() => {}} />);
    await act(async () => { await new Promise((r) => setTimeout(r, 450)); });
    expect($("[data-testid=lh-create]")!.textContent).toContain("Link monitoring comes with paid plans");
    act(() => root.unmount());
    host.remove();
    api.monitoringCoverage.mockClear();
    await mount(<MonitorOnCreate target="not a url" value={null} onChange={() => {}} />);
    await act(async () => { await new Promise((r) => setTimeout(r, 450)); });
    expect(api.monitoringCoverage).not.toHaveBeenCalled();
    expect($("[data-testid=lh-create]")).toBeNull();
  });
});
