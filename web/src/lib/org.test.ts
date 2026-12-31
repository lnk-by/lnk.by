import { beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "./session";

const api = {
  listOrganizations: vi.fn(),
  createOrganization: vi.fn(),
  entitlements: vi.fn(),
  billingCheckout: vi.fn(),
};
vi.mock("../api/client", () => ({ api }));

const { ensureActiveOrg } = await import("./org");
const { loadEntitlements } = await import("./entitlements");
const { annualLabel, checkoutChoice, ensureOrg, periodName, perPeriod, statsLabel } = await import("./plans");

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("t", "a@x.example");
  Object.values(api).forEach((f) => f.mockReset());
});

describe("ensureActiveOrg", () => {
  it("keeps a stored org that is still the caller's", async () => {
    session.setActiveOrg("o2");
    api.listOrganizations.mockResolvedValue([{ id: "o1" }, { id: "o2" }]);
    await ensureActiveOrg();
    expect(session.orgId).toBe("o2");
    expect(api.createOrganization).not.toHaveBeenCalled();
  });
  it("replaces a stale org with the first one", async () => {
    session.setActiveOrg("gone");
    api.listOrganizations.mockResolvedValue([{ id: "o1" }]);
    await ensureActiveOrg();
    expect(session.orgId).toBe("o1");
  });
  it("creates an org when there is none", async () => {
    api.listOrganizations.mockResolvedValue([]);
    api.createOrganization.mockResolvedValue({ id: "new" });
    await ensureActiveOrg();
    expect(api.createOrganization).toHaveBeenCalledWith("My organization");
    expect(session.orgId).toBe("new");
  });
});

describe("loadEntitlements", () => {
  it("loads the active org's entitlements", async () => {
    api.listOrganizations.mockResolvedValue([{ id: "o1" }]);
    api.entitlements.mockResolvedValue({ plan: 1 });
    expect(await loadEntitlements()).toEqual({ plan: 1 });
    expect(api.entitlements).toHaveBeenCalledWith("o1");
  });
  it("is null when no org ends up active", async () => {
    api.listOrganizations.mockResolvedValue([]);
    api.createOrganization.mockResolvedValue({ id: "" });
    expect(await loadEntitlements()).toBeNull();
  });
});

describe("plans helpers", () => {
  it("ensureOrg does nothing with an active org, else picks or creates one", async () => {
    session.setActiveOrg("o9");
    await ensureOrg();
    expect(api.listOrganizations).not.toHaveBeenCalled();
    session.setActiveOrg(null);
    api.listOrganizations.mockResolvedValue([]);
    api.createOrganization.mockResolvedValue({ id: "c1" });
    await ensureOrg();
    expect(session.orgId).toBe("c1");
  });

  it("labels stats levels, periods and annual discounts", () => {
    expect([0, 1, 2, 3, 9].map(statsLabel)).toEqual(["No analytics", "Total clicks", "Daily analytics", "Hourly + geo analytics", "Analytics"]);
    expect(perPeriod(1000, "USD", "month")).toMatch(/^\$10(\.00)?\/mo$/);
    expect(perPeriod(1000, "USD", "year")).toMatch(/\/yr$/);
    expect(periodName("year")).toBe("yearly");
    expect(periodName("month")).toBe("monthly");
    expect(annualLabel(17)).toBe("Annual · 2 months free");
    expect(annualLabel(10)).toBe("Annual · save 10%");
    expect(annualLabel(0)).toBe("Annual");
  });

  it("checkoutChoice routes each outcome", async () => {
    const preview = { quote: { plan: 2, currency: "USD", period: "month" } } as never;
    const navigate = vi.fn();
    api.billingCheckout.mockResolvedValueOnce({ status: "redirect", url: "/billing/fake/p1" });
    expect(await checkoutChoice(preview, navigate)).toBeNull();
    expect(navigate).toHaveBeenCalledWith("/billing/fake/p1");
    expect(api.billingCheckout).toHaveBeenCalledWith(2, "USD", "month", undefined);

    api.billingCheckout.mockResolvedValueOnce({ status: "redirect" });
    expect(await checkoutChoice(preview, navigate)).toBeNull();
    expect(navigate).toHaveBeenCalledOnce();

    api.billingCheckout.mockResolvedValueOnce({ status: "scheduled" });
    expect(await checkoutChoice(preview, navigate)).toBe("The change is scheduled for the end of the current period.");
    api.billingCheckout.mockResolvedValueOnce({ status: "pending", message: "Wait" });
    expect(await checkoutChoice(preview, navigate)).toBe("Wait");
    api.billingCheckout.mockResolvedValueOnce({ status: "pending" });
    expect(await checkoutChoice(preview, navigate)).toBe("The payment is being processed.");
    api.billingCheckout.mockResolvedValueOnce({ status: "changed" });
    expect(await checkoutChoice(preview, navigate)).toBe("Your plan has changed.");

    // a first paid plan carries the billing country and the chosen provider
    api.billingCheckout.mockResolvedValueOnce({ status: "redirect", url: "/billing/fake/p2" });
    expect(await checkoutChoice(preview, navigate, { billingCountry: "IL", provider: "cardcom" })).toBeNull();
    expect(api.billingCheckout).toHaveBeenLastCalledWith(2, "USD", "month", { billingCountry: "IL", provider: "cardcom" });
    expect(navigate).toHaveBeenLastCalledWith("/billing/fake/p2");
  });
});
