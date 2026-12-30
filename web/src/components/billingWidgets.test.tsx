// @vitest-environment jsdom
// PastDueBanner, BonusNote, SubscriptionTerm, TrendChart and the CountryBreakdown helpers.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdminSubscription, Plan } from "../api/types";
import { session } from "../lib/session";
import { addDays, todayIn } from "../lib/period";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { billingState: vi.fn(), setSubscriptionTerm: vi.fn(), removeSubscriptionTerm: vi.fn() };
vi.mock("../api/client", () => ({ api }));

const { PastDueBanner } = await import("./PastDueBanner");
const { BonusNote } = await import("./BonusNote");
const SubscriptionTerm = (await import("./SubscriptionTerm")).default;
const { TrendChart } = await import("./TrendChart");
const { countryName, flagEmoji } = await import("./CountryBreakdown");

beforeAll(() => {
  globalThis.ResizeObserver ??= class { observe() {} disconnect() {} unobserve() {} } as unknown as typeof ResizeObserver;
});

let host: HTMLDivElement | null = null;
function render(node: React.ReactNode) {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(<MemoryRouter>{node}</MemoryRouter>));
  return host;
}
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const btn = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text);
function type(el: Element, value: string) {
  const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : HTMLInputElement.prototype;
  act(() => {
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
  });
}

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  Object.values(api).forEach((f) => f.mockReset());
});
afterEach(() => { host?.remove(); host = null; });

describe("PastDueBanner", () => {
  it("stays hidden without an org or when the subscription is fine", async () => {
    render(<PastDueBanner />);
    await flush();
    expect(api.billingState).not.toHaveBeenCalled();
    host!.remove();
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o");
    api.billingState.mockResolvedValue({ status: "active" });
    render(<PastDueBanner />);
    await flush();
    expect(host!.querySelector("[role=alert]")).toBeNull();
  });

  it("warns while past due, with the retry date when known", async () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o");
    api.billingState.mockResolvedValue({ status: "past_due", planName: "Pro", subscription: { nextRetryAt: "2027-01-05T00:00:00Z" } });
    render(<PastDueBanner />);
    await flush();
    const alert = host!.querySelector("[role=alert]")!;
    expect(alert.querySelector("h3")?.textContent).toBe("The last payment for Pro failed");
    expect(alert.textContent).toMatch(/try again on .*2027/);
    expect(alert.querySelector("a")?.getAttribute("href")).toBe("/plan");
    host!.remove();
    api.billingState.mockResolvedValue({ status: "past_due", planName: "Pro", subscription: null });
    render(<PastDueBanner />);
    await flush();
    expect(host!.textContent).toContain("We’ll try again soon.");
  });
});

describe("BonusNote", () => {
  it("shows the bonus only when there is one, worded for the plans page", () => {
    render(<BonusNote ent={null} />);
    expect(host!.textContent).toBe("");
    host!.remove();
    render(<BonusNote ent={{ bonus: {} } as never} />);
    expect(host!.textContent).toBe("");
    host!.remove();
    render(<BonusNote ent={{ maxShortURLs: 400, bonus: { maxShortURLs: 300 } } as never} onPlans />);
    expect(host!.textContent).toMatch(/^.*Your bonus stays on any plan: .*300.*Referral bonus →$/);
    host!.remove();
    render(<BonusNote ent={{ maxShortURLs: 400, bonus: { maxShortURLs: 300 } } as never} />);
    expect(host!.textContent).toContain("Bonus on top of the plan:");
  });
});

describe("SubscriptionTerm", () => {
  const sub = (over: Partial<AdminSubscription> = {}) => ({
    orgId: "o1", status: "active", period: "month", periodEnd: "2027-01-15T00:00:00Z", periodsBilled: 3,
    termPeriods: null, termEndsAt: null, termThenPlan: null, termThenPlanName: null, ...over,
  }) as unknown as AdminSubscription;
  const plans = [{ plan: 0, name: "Free", priceCents: 0 }, { plan: 5, name: "Lite", priceCents: 0 }, { plan: 6, name: "Pro", priceCents: 900 }] as Plan[];

  it("hides for an ended subscription", () => {
    render(<SubscriptionTerm sub={sub({ status: "canceled" } as never)} plans={plans} onSaved={() => {}} />);
    expect(host!.textContent).toBe("");
  });

  it("sets a term ending a year out, offering only free plans to follow", async () => {
    const saved = { orgId: "o1" };
    api.setSubscriptionTerm.mockResolvedValue({ subscription: saved });
    const onSaved = vi.fn();
    render(<SubscriptionTerm sub={sub()} plans={plans} onSaved={onSaved} />);
    expect(host!.textContent).toContain("None: renews until cancelled.");
    expect([...host!.querySelectorAll("option")].map((o) => o.textContent)).toEqual(["Free", "Lite"]);
    const [total, billed] = host!.querySelectorAll("input");
    expect((total as HTMLInputElement).value).toBe("12");
    expect((billed as HTMLInputElement).value).toBe("3");
    expect(host!.textContent).toMatch(/Ends on .*2027/); // 9 more monthly payments from Jan 15
    type(host!.querySelector("select")!, "5");
    click(btn("Set term"));
    await flush();
    expect(api.setSubscriptionTerm).toHaveBeenCalledWith("o1", { termPeriods: 12, periodsBilled: 3, thenPlan: 5 });
    expect(onSaved).toHaveBeenCalledWith(saved);
  });

  it("refuses a term that ends before the current payment, and removes an existing one", async () => {
    api.removeSubscriptionTerm.mockRejectedValue(new Error("not allowed"));
    render(<SubscriptionTerm sub={sub({ termPeriods: 6, termEndsAt: "2027-04-15T00:00:00Z", termThenPlanName: "Lite", termThenPlan: 5 } as never)} plans={plans} onSaved={() => {}} />);
    expect(host!.textContent).toMatch(/Payment 3 of 6 · ends on .* · then Lite/);
    type(host!.querySelectorAll("input")[0], "2");
    expect(host!.textContent).toContain("The term must include the current payment.");
    expect(btn("Save term")?.hasAttribute("disabled")).toBe(true);
    click(btn("Remove term"));
    await flush();
    expect(host!.querySelector(".err")?.textContent).toBe("not allowed");
  });
});

describe("TrendChart", () => {
  it("draws a line per detector over the last 30 days and switches range", () => {
    const today = todayIn("UTC");
    const data = [
      { date: addDays(today, -1), count: 3, by: { heuristic: 3 } },
      { date: addDays(today, -40), count: 5, by: { webrisk: 5 } },
      { date: today, count: 1, by: { "": 1 } },
    ];
    render(<TrendChart data={data as never} tz="UTC" />);
    expect(host!.querySelector(".chart-head .muted")?.textContent).toBe(`4 · ${addDays(today, -29)} → ${today}`);
    click(btn("Table"));
    expect([...host!.querySelectorAll("thead th")].map((t) => t.textContent)).toEqual(expect.arrayContaining(["Lookalike check", "Not recorded (earlier)"]));
    click(btn("90d"));
    expect(host!.querySelector(".chart-head .muted")?.textContent).toBe(`9 · ${addDays(today, -89)} → ${today}`);
  });
});

describe("CountryBreakdown helpers", () => {
  it("names and flags ISO codes, with Unknown and a globe otherwise", () => {
    expect(countryName("JP")).toBe("Japan");
    expect(countryName("UNKNOWN")).toBe("Unknown");
    expect(countryName("eu")).toBe("eu");
    expect(flagEmoji("JP")).toBe("🇯🇵");
    expect(flagEmoji("UNKNOWN")).toBe("🌐");
  });
});
