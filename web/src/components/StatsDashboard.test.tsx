// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import type { SummaryParams } from "../api/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
// the time charts measure their width (jsdom has no ResizeObserver)
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

// A fake server: clicks in three cities of two countries (and some without a known country); the summary
// is narrowed by the country and city filters as the real one is (AND across dimensions, OR within one).
const CLICKS: { country: string; city?: string; n: number }[] = [
  { country: "IL", city: "IL|Tel Aviv District|Tel Aviv", n: 5 },
  { country: "IL", city: "IL|Haifa District|Haifa", n: 3 },
  { country: "FR", city: "FR|Île-de-France|Paris", n: 4 },
  // a Springfield in each of two countries: told apart by the country in the city value
  { country: "US", city: "US|Illinois|Springfield", n: 2 },
  { country: "US", city: "US|Missouri|Springfield", n: 1 },
  { country: "UNKNOWN", n: 6 },
];
function summary(p: SummaryParams, rows = CLICKS) {
  const f = p.filters ?? {};
  const kept = rows.filter((c) => (!f.country || f.country.includes(c.country)) && (!f.city || (c.city && f.city.includes(c.city))));
  const country: Record<string, number> = {};
  const city: Record<string, number> = {};
  for (const c of kept) {
    country[c.country] = (country[c.country] ?? 0) + c.n;
    if (c.city) city[c.city] = (city[c.city] ?? 0) + c.n;
  }
  const total = kept.reduce((a, c) => a + c.n, 0);
  return { from: p.from, to: p.to, tz: p.tz, total, bots: 0, visitors: 0, returning: 0, links: [], linkCount: 1, campaigns: [], dims: { country, city } };
}

let rows = CLICKS;
let rich = false; // add the other breakdowns, the time series and a breakdown series (the controls tests)
const today = new Date().toISOString().slice(0, 10);
function richer(p: SummaryParams, s: ReturnType<typeof summary>) {
  const byHour = Array.from({ length: 24 }, (_, h) => (h === 9 ? 4 : h % 5));
  return {
    ...s,
    visitors: 7, returning: 2, visitorPeriods: [{ period: "day", from: p.from, to: p.to }],
    byDay: { [today]: s.total }, byHourDate: { [today]: byHour }, byHour: { "9": 4, "10": 1 },
    historyFrom: "2026-01-01T00:00:00Z",
    dims: {
      ...s.dims,
      referrer: { "(direct)": 3, "news.example": 2, "(other)": 1 }, source: { link: 6, qr: 2 }, qr: { q1: 2, "(unknown)": 1 },
      ref: { mail: 3 }, utm_source: { fb: 2 }, utm_medium: { social: 2 }, utm_campaign: { xmas: 1 },
      device: { desktop: 4, mobile: 3, tablet: 1, other: 1 }, os: { ios: 2, macos: 1, linux: 1, chromeos: 1 }, browser: { chrome: 3, ie: 1 },
      visitors: { unique: 7, returning: 2 },
    },
    dimsByDay: { source: { link: { [today]: 6 }, qr: { [today]: 2 } }, visitors: { unique: { [today]: 7 } }, ref: { mail: { [today]: 3 } } },
    links: [{ key: "k1", clicks: s.total }],
    series: p.series ? { dim: p.series, values: ["IL", "(other)"], totals: { IL: 8, "(other)": 4 }, byDay: { IL: { [today]: 8 }, "(other)": { [today]: 4 } } } : undefined,
  };
}
let failing = false; // the summary request fails
const statsSummary = vi.fn((p: SummaryParams) =>
  failing ? Promise.reject(new Error("boom")) : Promise.resolve(rich ? richer(p, summary(p, rows)) : summary(p, rows)));
const never = () => new Promise(() => {});
const statsLive = vi.fn(() => Promise.resolve({ from: new Date(Date.now() - 59 * 60_000).toISOString(), minutes: Array.from({ length: 60 }, (_, i) => i % 7), total: 9, bots: 0 }));
const statsDecay = vi.fn(() => Promise.resolve({ from: today, to: today, tz: "UTC", maxAge: 90, byAge: Array.from({ length: 91 }, (_, a) => Math.max(0, 20 - a)), older: 3, young: 2, total: 210, historyFrom: "2026-01-01" }));
// every other call (geo status, QR codes…) just never answers; live and decay answer only in the controls tests
const api = new Proxy({ statsSummary } as Record<string, unknown>, {
  get: (o, k: string) => o[k] ?? (rich && k === "statsLive" ? statsLive : rich && k === "statsDecay" ? statsDecay : never),
});
vi.mock("../api/client", () => ({ api }));
const { StatsDashboard } = await import("./StatsDashboard");

let host: HTMLDivElement | null = null;
let root: ReturnType<typeof createRoot> | null = null;
function Where() {
  const l = useLocation();
  return <i className="where">{decodeURIComponent(l.search)}</i>;
}
async function render(search = "", level = 3, cityStats = true) {
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  act(() => root!.render(
    <MemoryRouter initialEntries={[`/analytics${search}`]}>
      <Routes><Route path="*" element={<><StatsDashboard scope={{}} level={level} cityStats={cityStats} /><Where /></>} /></Routes>
    </MemoryRouter>,
  ));
  await flush();
}
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const cardOf = (title: string) => [...host!.querySelectorAll(".card")].find((c) => c.querySelector("h2")?.textContent === title)!;
const cityRows = () => [...cardOf("Cities").querySelectorAll(".hbar-label")].map((b) => b.textContent!.trim());
const path = (c: string) => cardOf("Clicks by country").querySelector(`path[id="${c}"]`)!;
const where = () => host!.querySelector(".where")!.textContent!;

beforeEach(() => {
  rows = CLICKS;
  rich = false;
  failing = false;
  statsSummary.mockClear();
  localStorage.clear();
});
afterEach(() => { act(() => root?.unmount()); root = null; host?.remove(); host = null; });

describe("StatsDashboard: cities by country", () => {
  it("clicking a country shows only its cities, says so in the Cities header, and highlights it on the map", async () => {
    await render();
    expect(cityRows()).toHaveLength(5);
    expect(cardOf("Cities").querySelector(".filter-chip")).toBeNull();
    expect(path("IL").classList.contains("picked")).toBe(false);

    const israel = [...cardOf("Countries").querySelectorAll("button")].find((b) => b.textContent!.includes("Israel"))!;
    act(() => israel.click());
    await flush();
    expect(where()).toBe("?f=country:IL");
    expect(statsSummary).toHaveBeenLastCalledWith(expect.objectContaining({ filters: { country: ["IL"] } }));
    expect(cityRows()).toEqual([expect.stringContaining("Tel Aviv"), expect.stringContaining("Haifa")]);
    expect(cardOf("Cities").querySelector(".filter-chip")!.textContent).toContain("Israel");
    expect(path("IL").classList.contains("picked")).toBe(true);
    expect(path("FR").classList.contains("picked")).toBe(false);
  });

  it("the × in the Cities header shows every country's cities again", async () => {
    await render("?f=country:IL");
    expect(cityRows()).toHaveLength(2);
    const x = cardOf("Cities").querySelector<HTMLButtonElement>(".filter-chip button")!;
    expect(x.getAttribute("aria-label")).toContain("Israel");
    act(() => x.click());
    await flush();
    expect(where()).toBe("");
    expect(cityRows()).toHaveLength(5);
    expect(cardOf("Cities").querySelector(".filter-chip")).toBeNull();
    expect(cardOf("Clicks by country").querySelector("path.picked")).toBeNull();
  });

  it("cities of the same name in two countries stay apart, and picking one highlights its country", async () => {
    await render();
    const springfields = [...cardOf("Cities").querySelectorAll<HTMLButtonElement>("button.hbar-pick")].filter((b) => b.textContent!.includes("Springfield"));
    expect(springfields.map((b) => b.textContent)).toEqual([expect.stringContaining("Illinois"), expect.stringContaining("Missouri")]);
    act(() => springfields[1].click());
    await flush();
    expect(where()).toBe("?f=city:US|Missouri|Springfield");
    expect(path("US").classList.contains("picked")).toBe(true);
    // a city is not a country filter: the Cities header names no country
    expect(cardOf("Cities").querySelector(".filter-chip")).toBeNull();
  });

  it("clicking a country on the map picks it, like the list", async () => {
    await render();
    act(() => path("FR").dispatchEvent(new MouseEvent("click", { bubbles: true })));
    await flush();
    expect(where()).toBe("?f=country:FR");
    expect(cityRows()).toEqual([expect.stringContaining("Paris")]);
  });
});

describe("StatsDashboard: the world map", () => {
  it("is shown next to the countries, on the heatmap's scale", async () => {
    await render();
    const map = cardOf("Clicks by country");
    expect(map).toBeTruthy();
    expect(path("IL").classList.contains("heat-5")).toBe(true); // 8, the busiest
    expect(map.querySelectorAll(".heat-legend .heat-cell")).toHaveLength(5);
  });

  it("with no known country it is still shown, and says why it is grey", async () => {
    rows = [{ country: "UNKNOWN", n: 3 }];
    await render();
    expect(cardOf("Clicks by country").textContent).toContain("None of these clicks has a known country");
  });

  it("below stats level 3 it is a blurred sample under the upgrade note, not missing", async () => {
    await render("", 2, false);
    const map = cardOf("Clicks by country");
    expect(map.closest(".locked-content")).not.toBeNull();
    expect(map.querySelector('path[class*="heat-"]')).not.toBeNull();
  });
});

// the rest of the dashboard around the geography cards: its controls still drive the page
const setValue = (el: HTMLInputElement | HTMLSelectElement, v: string) => act(() => {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, v);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
});
const buttonIn = (scope: Element, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent === text)!;
const group = (label: string) => host!.querySelectorAll<HTMLElement>(`[aria-label="${label}"]`);

// many renders of the whole page each: room for a slow (coverage) run
describe("StatsDashboard: controls", { timeout: 30_000 }, () => {
  beforeEach(() => { rich = true; });

  it("period, comparison and time zone ask the server again", async () => {
    // Switching to UTC only changes the request when the local zone is not UTC: CI runners are in UTC.
    const resolved = Intl.DateTimeFormat.prototype.resolvedOptions;
    const zone = vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions")
      .mockImplementation(function (this: Intl.DateTimeFormat) { return { ...resolved.call(this), timeZone: "Asia/Jerusalem" }; });
    onTestFinished(() => zone.mockRestore());
    await render();
    const calls = () => statsSummary.mock.calls.length;
    let n = calls();
    const period = group("Period")[0];
    act(() => [...period.querySelectorAll("button")][0].click());
    await flush();
    expect(calls()).toBeGreaterThan(n);
    act(() => buttonIn(period, "Custom").click());
    await flush();
    const [from, to] = [...host!.querySelectorAll<HTMLInputElement>('.dash-controls input[type="date"]')];
    setValue(from, "2026-12-01");
    setValue(to, today);
    await flush();
    expect(statsSummary).toHaveBeenCalledWith(expect.objectContaining({ from: "2026-12-01", to: today }));

    const compare = host!.querySelector<HTMLSelectElement>(".dash-controls select")!;
    for (const v of ["year", "none", "custom", "previous"]) {
      setValue(compare, v);
      await flush();
      if (v === "custom") {
        const dates = host!.querySelectorAll<HTMLInputElement>('.dash-controls input[type="date"]');
        const starting = dates[dates.length - 1];
        setValue(starting, "2026-11-01");
        await flush();
      }
    }
    n = calls();
    act(() => buttonIn(group("Time zone")[0], "UTC").click());
    await flush();
    expect(statsSummary).toHaveBeenLastCalledWith(expect.objectContaining({ tz: "UTC" }));
    expect(calls()).toBeGreaterThan(n);
    expect(host!.textContent).toContain("Your plan keeps statistics from");
  });

  it("breakdown pickers, chart lines and the filter chips", async () => {
    await render("?f=device:mobile&f=country:IL");
    // the breakdown card: each click breakdown in turn
    const dimSelects = () => [...host!.querySelectorAll<HTMLSelectElement>("select.dim-select")];
    const cardSelect = dimSelects().find((sel) => sel.closest(".card")?.querySelector("h2")?.textContent === "Sources and tags")!;
    for (const d of ["qr", "ref", "utm_source", "utm_medium", "utm_campaign", "source"]) setValue(cardSelect, d);
    expect(cardOf("Sources and tags").textContent).toContain("Link clicks");
    // technology
    const tech = cardOf("Technology");
    act(() => buttonIn(tech, "OS").click());
    expect(tech.textContent).toContain("iOS");
    act(() => buttonIn(tech, "Browser").click());
    expect(tech.textContent).toContain("Internet Explorer");
    // lines: by each breakdown, toggling values on and off
    const linesBy = dimSelects().find((sel) => sel.getAttribute("aria-label") === "Lines by")!;
    for (const d of ["visitors", "qr", "ref", "source"]) {
      setValue(linesBy, d);
      const boxes = () => [...host!.querySelector(".line-picks")!.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
      act(() => boxes()[1]?.click());
      act(() => boxes()[2]?.click());
    }
    const on = () => host!.querySelector(".line-picks")!.querySelectorAll(".line-pick.on").length;
    expect(on()).toBeGreaterThan(1);
    const first = host!.querySelector(".line-picks")!.querySelector<HTMLInputElement>(".line-pick.on input")!;
    act(() => first.click());
    // the filter chips (in the dimensions' order: country first): one taken off, then all
    const bar = host!.querySelector(".filter-bar")!;
    act(() => bar.querySelector<HTMLButtonElement>(".filter-chip button")!.click());
    await flush();
    expect(where()).toBe("?f=device:mobile");
    act(() => buttonIn(host!.querySelector(".filter-bar")!, "Clear filters").click());
    await flush();
    expect(where()).toBe("");
  });

  it("breakdown over time, link decay and live", async () => {
    await render();
    const trend = cardOf("Breakdown over time");
    const [dimSel, style] = [...trend.querySelectorAll<HTMLSelectElement>("select")];
    setValue(dimSel, "device");
    await flush();
    expect(statsSummary).toHaveBeenLastCalledWith(expect.objectContaining({ series: "device" }));
    setValue(style, "stacked");
    expect(localStorage.getItem("lnk.trend.stacked")).toBe("1");
    setValue(style, "lines");

    const decay = cardOf("Link decay");
    expect(decay.textContent).toContain("Half-life");
    act(() => buttonIn(decay, "Cumulative %").click());
    act(() => buttonIn(decay, "Per day").click());
    act(() => buttonIn(decay, "Selected period").click());
    await flush();
    expect(statsDecay).toHaveBeenLastCalledWith(expect.objectContaining({ since: undefined }));
    act(() => buttonIn(decay, "Since creation").click());
    await flush();

    expect(statsLive).toHaveBeenCalled();
    const n = statsLive.mock.calls.length;
    act(() => { document.dispatchEvent(new Event("visibilitychange")); });
    await flush();
    expect(statsLive.mock.calls.length).toBeGreaterThan(n);
  });

  it("compares items side by side, and says when the summary fails", async () => {
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    const items = [{ id: "a", label: "A", scope: { keys: ["a"] } }, { id: "b", label: "B", scope: { keys: ["b"] } }];
    act(() => root!.render(<MemoryRouter><StatsDashboard scope={{}} level={3} cityStats items={items} /></MemoryRouter>));
    await flush();
    expect(host.textContent).toContain("Comparing 2 items side by side");
    act(() => root!.unmount());
    host.remove();

    failing = true;
    await render();
    expect(host!.querySelector(".err")!.textContent).toBe("boom");
  });
});
