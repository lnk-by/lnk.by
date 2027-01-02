// @vitest-environment jsdom
import { act, type ReactElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { ConversionReport, ConversionSettingsView } from "../api/types";
import { session } from "../lib/session";
import { fmtRevenue, pct } from "../lib/conversions";
import { ConversionsPanel } from "./ConversionsPanel";
import { ConversionTrackingControl } from "./ConversionTrackingControl";

const api = vi.hoisted(() => ({ statsConversions: vi.fn(), conversionsExport: vi.fn() }));
vi.mock("../api/client", async (orig) => ({ ...(await orig<typeof import("../api/client")>()), api }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement | undefined;
let root: Root | undefined;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
async function mount(el: ReactElement) {
  const h = document.createElement("div");
  document.body.appendChild(h);
  host = h;
  const r = createRoot(h);
  root = r;
  act(() => r.render(<MemoryRouter>{el}</MemoryRouter>));
  await flush();
  return h;
}
afterEach(() => {
  if (root) act(() => root!.unmount());
  host?.remove();
  root = undefined;
  host = undefined;
});
const click = async (h: HTMLElement, text: string) => {
  const b = [...h.querySelectorAll("button")].find((x) => x.textContent === text)!;
  expect(b, text).toBeTruthy();
  act(() => b.click());
  await flush();
};

const counts = { clicks: 0, leads: 0, sales: 0, refunds: 0, revenue: {} };
const report = (over: Partial<ConversionReport> = {}): ConversionReport => ({
  from: "2026-12-01", to: "2026-12-30", tz: "UTC", clicks: 200, leads: 20, sales: 5, refunds: 1, revenue: { USD: 24900, EUR: 1000 },
  unverified: 2, customers: 18,
  currencies: [{ currency: "USD", sales: 29900, refunds: -5000, net: 24900 }, { currency: "EUR", sales: 1000, refunds: 0, net: 1000 }],
  byDay: [],
  breakdowns: {
    link: [{ ...counts, value: "promo", clicks: 150, leads: 15, sales: 4, revenue: { USD: 19900 } }, { ...counts, value: "(unattributed)", sales: 1, revenue: { EUR: 1000 } }],
    campaign: [{ ...counts, value: "c1", clicks: 150, sales: 4 }, { ...counts, value: "(none)", clicks: 50, sales: 1 }],
    country: [{ ...counts, value: "DE", clicks: 10, sales: 1 }],
  },
  ...over,
});

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("t", "a@x.example");
  session.setActiveOrg("o1");
  Object.values(api).forEach((f) => f.mockReset());
});

describe("conversion formatting", () => {
  it("formats revenue per currency, never summed across currencies", () => {
    expect(fmtRevenue({ USD: 4999, EUR: 1000, JPY: 0 })).toBe("$49.99 · €10");
    expect(fmtRevenue({})).toBe("—");
    expect(fmtRevenue({ JPY: 500 })).toBe("¥500");
    expect(pct(1, 8)).toBe("12.5%");
    expect(pct(3, 0)).toBe("—");
  });
});

describe("ConversionsPanel", () => {
  it("shows the funnel, revenue per currency and breakdowns of the scope", async () => {
    api.statsConversions.mockResolvedValue(report());
    const h = await mount(<ConversionsPanel keys={["promo", "b"]} campaigns={{ c1: "Spring" }} />);
    const q = api.statsConversions.mock.calls[0][0];
    expect(q.keys).toEqual(["promo", "b"]);
    expect(q.from).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    const tiles = [...h.querySelectorAll('[aria-label="Funnel"] [role=listitem]')].map((x) => x.textContent);
    expect(tiles[0]).toContain("200");
    expect(tiles[1]).toContain("20");
    expect(tiles[1]).toContain("10% of clicks");
    expect(tiles[2]).toContain("2.5% of clicks");
    expect(tiles[3]).toContain("$249 · €10");
    expect(tiles[3]).toContain("1 refund");
    expect(h.textContent).toContain("2 of these were reported by browsers (unverified).");
    expect(h.querySelector('[aria-label="Revenue by currency"]')!.textContent).toContain("-$50");
    const linkRows = [...h.querySelectorAll('[aria-label="Conversions by link"] tbody tr')].map((r) => r.querySelector("td")!.textContent);
    expect(linkRows).toEqual(["promo", "Not from a link"]);
    await click(h, "Campaign");
    const campRows = [...h.querySelectorAll('[aria-label="Conversions by campaign"] tbody tr')].map((r) => r.querySelector("td")!.textContent);
    expect(campRows).toEqual(["Spring", "No campaign"]);
    await click(h, "Device");
    expect(h.textContent).toContain("No conversions in this period.");
  });

  it("exports the scope as CSV", async () => {
    api.statsConversions.mockResolvedValue(report());
    api.conversionsExport.mockResolvedValue({ blob: new Blob(["x"]), name: "lnkby-conversions.csv" });
    const createObjectURL = vi.fn(() => "blob:x");
    Object.assign(URL, { createObjectURL, revokeObjectURL: vi.fn() });
    const download = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const h = await mount(<ConversionsPanel keys={["promo"]} />);
    expect([...h.querySelectorAll("[aria-pressed]")].map((b) => b.textContent)).not.toContain("Link"); // one link: no link breakdown
    // ...so it opens on campaigns, not on the link table it doesn't offer.
    expect(h.querySelector('[aria-pressed="true"]')!.textContent).toBe("Campaign");
    expect(h.querySelector('[aria-label="Conversions by link"]')).toBeNull();
    expect(h.querySelector('[aria-label="Conversions by campaign"]')).not.toBeNull();
    await click(h, "Export CSV");
    expect(api.conversionsExport.mock.calls[0][0].keys).toEqual(["promo"]);
    expect(createObjectURL).toHaveBeenCalled();
    expect(download).toHaveBeenCalled();
    download.mockRestore();
  });

  it("shows a load or export failure, and reloads for another range", async () => {
    api.statsConversions.mockRejectedValueOnce(new ApiError(500, "failed to build the report"));
    const h = await mount(<ConversionsPanel campaign="c1" />);
    expect(api.statsConversions.mock.calls[0][0]).toMatchObject({ campaign: "c1", keys: undefined });
    expect(h.querySelector(".err")!.textContent).toBe("failed to build the report");
    expect(h.textContent).not.toContain("isn't included in your plan");

    // a single currency: no per-currency table, and no browser note without unverified conversions
    api.statsConversions.mockResolvedValue(report({ unverified: 0, currencies: [{ currency: "USD", sales: 100, refunds: 0, net: 100 }], revenue: { USD: 100 } }));
    await click(h, "7 days");
    expect(api.statsConversions).toHaveBeenCalledTimes(2);
    expect(h.querySelector('[aria-label="Revenue by currency"]')).toBeNull();
    expect(h.textContent).not.toContain("reported by browsers");

    api.conversionsExport.mockRejectedValue(new Error("Export failed: 403"));
    await click(h, "Export CSV");
    expect(h.querySelector(".err")!.textContent).toBe("Export failed: 403");
  });

  it("explains a plan without conversion tracking", async () => {
    api.statsConversions.mockRejectedValue(new ApiError(403, "conversion tracking is not available on plan 0"));
    const h = await mount(<ConversionsPanel />);
    expect(h.textContent).toContain("Conversion tracking isn't included in your plan.");
    expect(h.textContent).not.toContain("Export CSV");
  });
});

describe("ConversionTrackingControl", () => {
  const org = (over: Partial<ConversionSettingsView> = {}): ConversionSettingsView => ({ enabled: true, model: "last", windowDays: 90, available: true, limit: 1000, used: 0, month: "2026-12", ...over });

  it("offers inherit (with the org default), on and off", async () => {
    const onChange = vi.fn();
    const h = await mount(<ConversionTrackingControl value="inherit" onChange={onChange} org={org()} />);
    const sel = h.querySelector<HTMLSelectElement>('[aria-label="Conversion tracking"]')!;
    expect([...sel.options].map((o) => o.textContent)).toEqual(["Organization default (on)", "On", "Off"]);
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(sel, "off");
      sel.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(onChange).toHaveBeenCalledWith("off");
  });

  it("disables On without the plan, but keeps a link already on selectable", async () => {
    let h = await mount(<ConversionTrackingControl value="inherit" onChange={() => {}} org={org({ available: false, enabled: false })} />);
    let on = h.querySelector<HTMLSelectElement>('[aria-label="Conversion tracking"]')!.options[1];
    expect(on.disabled).toBe(true);
    expect(h.textContent).toContain("Conversion tracking isn't included in your plan.");
    act(() => root!.unmount());
    host!.remove();
    h = await mount(<ConversionTrackingControl value="on" onChange={() => {}} org={org({ available: false })} />);
    on = h.querySelector<HTMLSelectElement>('[aria-label="Conversion tracking"]')!.options[1];
    expect(on.disabled).toBe(false);
  });

  it("notes that landing-page links don't pass the id on", async () => {
    const h = await mount(<ConversionTrackingControl value="on" onChange={() => {}} org={org()} landingPage />);
    expect(h.textContent).toContain("Links that open a landing page don't pass a click id on yet.");
  });
});
