// @vitest-environment jsdom
// Usage meters and the upgrade/invite nudges (UsageMeter, Upgrade, LimitNudge, Gated) with the API mocked.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { OrgUsage, ReferralTerms, UsageMeter as Meter } from "../api/types";
import { session } from "../lib/session";
import type { UsageState } from "../lib/useUsage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const api = { orgUsage: vi.fn(), referralTerms: vi.fn(), listOrganizations: vi.fn() };
vi.mock("../api/client", () => ({ api }));

const { FullActions, meterFull, UsageList, UsageMeter } = await import("./UsageMeter");
const { LockOverlay, UpgradeOrInvite, BonusHint } = await import("./Upgrade");
const { LimitNudge } = await import("./LimitNudge");
const { Gated } = await import("./Gated");
const { useUsage } = await import("../lib/useUsage");

const terms = (over: Partial<ReferralTerms> = {}): ReferralTerms => ({
  enabled: true, maxReferrals: 10, holdDays: 30, rates: { USD: { maxCampaigns: 100 } }, maxCounted: null, minPayment: null,
  milestones: { customKeys: 3 }, perReferrals: {}, resumeDays: 90, active: 0, waiting: 0, bonus: {}, flags: [], ...over,
});
const meter = (used: number, limit: number, bonus = 0): Meter => ({ used, limit, plan: limit - bonus, bonus }) as Meter;
const usage = (meters: Record<string, Meter>, isAdmin = true, threshold = 0): OrgUsage =>
  ({ orgId: "o1", meters, nudgeThresholdPct: threshold, isAdmin }) as unknown as OrgUsage;
const state = (u: OrgUsage | null, tm: ReferralTerms | null = terms()): UsageState => ({ usage: u, terms: tm, orgName: "Acme", reload: () => {} });

function Where() {
  return <i className="where">{useLocation().pathname + useLocation().search}</i>;
}
let host: HTMLDivElement | null = null;
function render(node: React.ReactNode, path = "/links") {
  host = document.createElement("div");
  document.body.appendChild(host);
  act(() => createRoot(host!).render(
    <MemoryRouter initialEntries={[path]}>
      <Routes><Route path="*" element={<>{node}<Where /></>} /></Routes>
    </MemoryRouter>,
  ));
  return host;
}
const where = () => host!.querySelector(".where")!.textContent;
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });
const click = (el: Element | null | undefined) => act(() => { (el as HTMLElement).click(); });
const byText = (text: string) => [...host!.querySelectorAll("a,button")].find((e) => e.textContent?.includes(text));

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  Object.values(api).forEach((f) => f.mockReset());
});
afterEach(() => { host?.remove(); host = null; });

describe("UsageMeter", () => {
  it("shows the label, a progress bar, the bonus and Upgrade + Invite for a rewarded field", () => {
    render(<UsageMeter field="maxCampaigns" state={state(usage({ maxCampaigns: meter(4, 5, 2) }))} />);
    expect(host!.querySelector(".usage-meter")?.className).toContain("usage-warn");
    expect(host!.querySelector("[role=progressbar]")?.getAttribute("aria-valuenow")).toBe("80");
    expect(host!.querySelector(".usage-bonus")?.textContent).toContain("+2 bonus");
    expect(byText("Get more free")?.getAttribute("href")).toBe("/referrals");
    click(byText("Upgrade"));
    expect(where()).toBe("/plan");
  });

  it("tells a member to ask an admin, with a request link for request meters", () => {
    render(<UsageMeter field="maxShortURLs" state={state(usage({ maxShortURLs: meter(10, 10) }, false))} />);
    expect(host!.querySelector(".usage-meter")?.className).toContain("usage-full");
    expect(host!.querySelector(".usage-ask")?.textContent).toContain("Ask an admin of Acme to upgrade");
    const req = byText("Request more");
    expect(req?.getAttribute("href")).toBe("/requests/new?type=more_capacity&meter=maxShortURLs");
  });

  it("offers nothing below the threshold, and has no bar for unlimited", () => {
    render(<UsageMeter field="maxCampaigns" state={state(usage({ maxCampaigns: meter(1, 10) }, true, 80))} />);
    expect(host!.querySelector(".usage-actions")).toBeNull();
    host!.remove();
    render(<UsageMeter field="maxCampaigns" state={state(usage({ maxCampaigns: meter(7, -1) }))} />);
    expect(host!.querySelector("[role=progressbar]")).toBeNull();
    expect(host!.textContent).toContain("7 campaigns · unlimited");
  });

  it("renders nothing without usage or the meter, and uses the campaign meter", () => {
    render(<UsageMeter field="maxCampaigns" state={state(null)} />);
    expect(host!.querySelector(".usage-meter")).toBeNull();
    host!.remove();
    const s = state({ ...usage({}), campaign: meter(3, 3) } as OrgUsage);
    expect(meterFull(s, "maxUrlsPerCampaign")).toBe(true);
    expect(meterFull(s, "maxCampaigns")).toBe(false);
    render(<UsageList state={s} fields={["maxUrlsPerCampaign", "maxCampaigns"]} />);
    expect(host!.querySelectorAll(".usage-meter")).toHaveLength(1);
  });

  it("FullActions offers a big Upgrade for more", () => {
    render(<FullActions field="maxRouters" state={state(usage({}))} />);
    expect(byText("Upgrade for more")?.className).not.toContain("btn-sm");
    host!.remove();
    render(<FullActions field="maxRouters" state={state(null)} />);
    expect(host!.querySelector(".usage-actions")).toBeNull();
  });
});

describe("UpgradeOrInvite / LockOverlay / Gated", () => {
  it("is a plain Upgrade until the bonus context loads", () => {
    render(<LockOverlay note="Locked" field="customKeys" />);
    expect(host!.textContent).toContain("Locked");
    expect(byText("Upgrade to unlock")).toBeTruthy();
    expect(byText("Get more free")).toBeUndefined();
  });

  it("adds Invite and the reward line for an admin once loaded", async () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o-ctx-1");
    api.orgUsage.mockResolvedValue({ isAdmin: true });
    api.referralTerms.mockResolvedValue(terms());
    api.listOrganizations.mockResolvedValue([{ id: "o-ctx-1", name: "Acme" }]);
    render(<><UpgradeOrInvite field="customKeys" /><BonusHint field="maxCampaigns" /></>);
    await flush();
    expect(byText("Get more free")).toBeTruthy();
    expect(host!.querySelector(".usage-hint")).not.toBeNull();
  });

  it("asks a member to ask an admin", async () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o-ctx-2");
    api.orgUsage.mockRejectedValue(new Error("x"));
    api.referralTerms.mockRejectedValue(new Error("x"));
    api.listOrganizations.mockRejectedValue(new Error("x"));
    render(<UpgradeOrInvite field="customKeys" />);
    await flush();
    expect(host!.textContent).toContain("Ask an admin of your organization to upgrade");
  });

  it("Gated shows the content at the level, else blurred behind a lock", () => {
    render(<Gated need={2} level={2}><b className="c">data</b></Gated>);
    expect(host!.querySelector(".locked-wrap")).toBeNull();
    host!.remove();
    render(<Gated need={3} level={2}><b className="c">data</b></Gated>);
    expect(host!.querySelector(".locked-content .c")).not.toBeNull();
    expect(host!.textContent).toContain("Available on a higher plan");
  });
});

describe("LimitNudge", () => {
  it("offers an appeal for a refused URL, prefilled with the target", () => {
    render(<LimitNudge error="We can't shorten this link: unsafe URL" target="https://bad.example" />);
    const a = byText("Appeal")!;
    const q = new URLSearchParams(a.getAttribute("href")!.split("?")[1]);
    expect(Object.fromEntries(q)).toEqual({ type: "blocked_appeal", kind: "target", value: "https://bad.example" });
  });

  it("offers an appeal for a brand-reserved short code with the code", () => {
    render(<LimitNudge error={'short code "nike" is reserved by its brand owner'} />);
    expect(new URLSearchParams(byText("Appeal")!.getAttribute("href")!.split("?")[1]).get("value")).toBe("nike");
  });

  it("offers Upgrade for a plan limit and nothing for other errors", () => {
    render(<LimitNudge error="campaign quota of 10 reached" />);
    expect(byText("Upgrade")).toBeTruthy();
    host!.remove();
    render(<LimitNudge error="target is required" />);
    expect(host!.querySelector(".limit-nudge")).toBeNull();
    host!.remove();
    render(<LimitNudge error={null} />);
    expect(host!.querySelector(".limit-nudge")).toBeNull();
  });
});

describe("useUsage", () => {
  function Probe({ campaign }: { campaign?: string }) {
    const s = useUsage(campaign);
    return <i className="probe">{JSON.stringify({ meters: Object.keys(s.usage?.meters ?? {}), org: s.orgName, terms: !!s.terms })}</i>;
  }
  const probe = () => JSON.parse(host!.querySelector(".probe")!.textContent!);

  it("loads nothing when signed out", async () => {
    render(<Probe />);
    await flush();
    expect(api.orgUsage).not.toHaveBeenCalled();
    expect(probe()).toEqual({ meters: [], org: "", terms: false });
  });

  it("loads usage, terms and the org name; falls back to the org's usage for a stale campaign", async () => {
    session.signIn("t", "a@x.example");
    session.setActiveOrg("o-use");
    api.listOrganizations.mockResolvedValue([{ id: "o-use", name: "Org U" }]);
    api.orgUsage.mockImplementation(async (_o: string, c?: string) => {
      if (c) throw new Error("stale");
      return usage({ maxShortURLs: meter(1, 5) });
    });
    api.referralTerms.mockResolvedValue(terms());
    render(<Probe campaign="gone" />);
    await flush();
    await flush();
    expect(probe()).toEqual({ meters: ["maxShortURLs"], org: "Org U", terms: true });
    expect(api.orgUsage).toHaveBeenCalledWith("o-use", "gone");
    expect(api.orgUsage).toHaveBeenCalledWith("o-use");
  });
});
