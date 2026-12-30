// The request wrapper (headers, bodies, errors), the query-building endpoints and the file downloads of
// api/client.ts, against a stubbed fetch. client.test.ts covers uploads, imports, filters and totals.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { session } from "../lib/session";
import { api, ApiError, BASE } from "./client";

type Call = { url: string; path: string; method: string; headers: Record<string, string>; body: unknown };
let calls: Call[] = [];

// Answers every fetch with reply (a Response factory), recording the call.
function stub(reply: (url: string) => Response = () => json({})) {
  calls = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
    const body = typeof init.body === "string" ? JSON.parse(init.body) : init.body;
    calls.push({ url, path: url.slice(BASE.length), method: init.method ?? "GET", headers: (init.headers ?? {}) as Record<string, string>, body });
    return reply(url);
  }));
}
const json = (b: unknown, status = 200, headers: Record<string, string> = {}) => new Response(JSON.stringify(b), { status, headers });
const last = () => calls[calls.length - 1];
const query = (c: Call = last()) => new URL(c.url, "http://x").searchParams;

beforeEach(() => {
  localStorage.clear();
  session.signOut();
  session.signIn("tok", "a@x.example");
  session.setActiveOrg("org1");
  stub();
});
afterEach(() => vi.unstubAllGlobals());

describe("request", () => {
  it("sends the token, the org on org-scoped calls only, and JSON bodies", async () => {
    await api.createCampaign("Spring");
    expect(last()).toMatchObject({ path: "/campaigns", method: "POST", body: { name: "Spring" } });
    expect(last().headers).toEqual({ Authorization: "Bearer tok", "X-Org-Id": "org1", "Content-Type": "application/json" });
    await api.me();
    expect(last().headers).toEqual({ Authorization: "Bearer tok" });
  });

  it("uses an explicit org over the active one", async () => {
    await api.listQRCodes("k", "other");
    expect(last().headers["X-Org-Id"]).toBe("other");
    await api.entitlements("o7");
    expect(last().headers["X-Org-Id"]).toBe("o7");
  });

  it("leaves the token off anonymous calls", async () => {
    await api.login("a@x.example", "pw");
    expect(last().headers.Authorization).toBeUndefined();
    await api.createShortURL({ target: "https://a.example" }, { anonymous: true });
    expect(last().headers).toEqual({ "Content-Type": "application/json" });
    await api.createShortURL({ target: "https://a.example" });
    expect(last().headers["X-Org-Id"]).toBe("org1");
  });

  it("returns parsed JSON, raw text, or an empty string", async () => {
    stub(() => json([1, 2]));
    expect(await api.listPlans()).toEqual([1, 2]);
    stub(() => new Response("plain", { status: 200 }));
    expect(await api.listPlans()).toBe("plain");
    stub(() => new Response(null, { status: 204 }));
    expect(await api.deletePlan(1)).toBe("");
  });

  it("throws an ApiError with the server's message and body", async () => {
    stub(() => json({ error: "limit reached", field: "maxShortURLs" }, 402));
    const err = await api.createCampaign("x").catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ status: 402, message: "limit reached", data: { error: "limit reached", field: "maxShortURLs" }, name: "ApiError" });
  });

  it("falls back to the status text, then a generic message", async () => {
    stub(() => new Response("oops", { status: 500, statusText: "Internal Server Error" }));
    await expect(api.me()).rejects.toMatchObject({ status: 500, message: "Internal Server Error" });
    stub(() => new Response("", { status: 500 }));
    await expect(api.me()).rejects.toMatchObject({ message: "Request failed." });
  });

  it("signs out on a 401 of an authenticated call, not of an anonymous one", async () => {
    stub(() => json({ error: "bad credentials" }, 401));
    await expect(api.login("a", "b")).rejects.toMatchObject({ status: 401 });
    expect(session.isLoggedIn).toBe(true);
    await expect(api.me()).rejects.toMatchObject({ status: 401 });
    expect(session.isLoggedIn).toBe(false);
  });

  it("announces a blocked account on a 403 naming the account status", async () => {
    const seen: unknown[] = [];
    const on = (e: Event) => seen.push((e as CustomEvent).detail);
    window.addEventListener("account-blocked", on);
    try {
      stub(() => json({ error: "account blocked", note: "spam" }, 403));
      await expect(api.me()).rejects.toMatchObject({ status: 403 });
      stub(() => json({ error: "forbidden" }, 403));
      await expect(api.me()).rejects.toMatchObject({ status: 403 });
    } finally {
      window.removeEventListener("account-blocked", on);
    }
    expect(seen).toEqual([{ message: "account blocked", note: "spam" }]);
  });

  it("logout swallows failures", async () => {
    stub(() => json({ error: "x" }, 500));
    await expect(api.logout()).resolves.toBeUndefined();
  });
});

describe("endpoints", () => {
  // [call, method, path, body?]
  const cases: [string, () => Promise<unknown>, string, string, unknown?][] = [
    ["devLogin", () => api.devLogin("a@x"), "POST", "/dev/login", { email: "a@x" }],
    ["signup", () => api.signup("a@x", "A", "pw"), "POST", "/auth/signup", { email: "a@x", name: "A", password: "pw" }],
    ["verifyCode", () => api.verifyCode("a@x", "123"), "POST", "/auth/verify-code", { email: "a@x", code: "123" }],
    ["resetPassword", () => api.resetPassword("t", "pw"), "POST", "/auth/reset", { token: "t", password: "pw" }],
    ["deleteAPIToken", () => api.deleteAPIToken("a/b"), "DELETE", "/apitokens/a%2Fb"],
    ["updateNotification", () => api.updateNotification("n 1", {} as never), "PUT", "/notifications/subscriptions/n%201", {}],
    ["deletePageSubmissions all", () => api.deletePageSubmissions("p"), "DELETE", "/landingpages/p/submissions"],
    ["deletePageSubmissions some", () => api.deletePageSubmissions("p", ["s1"]), "DELETE", "/landingpages/p/submissions", { ids: ["s1"] }],
    ["pageSubmissions", () => api.pageSubmissions("p", "2026-01-01T00:00:00Z"), "GET", "/landingpages/p/submissions?before=2026-01-01T00%3A00%3A00Z"],
    ["changeMemberRole", () => api.changeMemberRole("o", "c", "admin" as never), "PATCH", "/organizations/o/members/c", { role: "admin" }],
    ["moveOrgContent", () => api.moveOrgContent("o", { newOrgName: "N" }), "POST", "/organizations/o/move-content", { newOrgName: "N" }],
    ["createRequest no org", () => api.createRequest("plan" as never, {} as never, { noOrg: true }), "POST", "/requests", { type: "plan", payload: {} }],
    ["rejectRequest", () => api.rejectRequest("r1", "no"), "POST", "/requests/r1/reject", { comment: "no" }],
    ["approveRequest", () => api.approveRequest("r1"), "POST", "/requests/r1/approve", {}],
    ["fraudTrend", () => api.fraudTrend(7, "UTC"), "GET", "/admin/fraud-trend?days=7&tz=UTC&by=detector"],
    ["listUsers", () => api.listUsers("blocked"), "GET", "/admin/users?status=blocked"],
    ["listAdminOrgs", () => api.listAdminOrgs(), "GET", "/admin/organizations"],
    ["setSetting", () => api.setSetting("a b", "1"), "PUT", "/settings/a%20b", { value: "1" }],
    ["billingQuote", () => api.billingQuote(2, "USD", "year"), "POST", "/billing/quote", { plan: 2, currency: "USD", period: "year" }],
    ["billingCheckout", () => api.billingCheckout(2, "USD", "month"), "POST", "/billing/checkout"],
    ["billingCheckout with a provider", () => api.billingCheckout(2, "USD", "month", { billingCountry: "IL", provider: "cardcom" }), "POST", "/billing/checkout",
      { plan: 2, currency: "USD", period: "month", billingCountry: "IL", provider: "cardcom" }],
    ["paymentOptions pre-filled", () => api.paymentOptions(), "GET", "/billing/payment-options"],
    ["paymentOptions", () => api.paymentOptions("I L"), "GET", "/billing/payment-options?country=I%20L"],
    ["providerClientConfig", () => api.providerClientConfig("pad dle"), "GET", "/billing/providers/pad%20dle/client-config"],
    ["providerRules", () => api.providerRules(), "GET", "/billing/provider-rules"],
    ["setProviderRules", () => api.setProviderRules([{ country: "IL", providers: ["cardcom"] }], ["paddle"]), "PUT", "/billing/provider-rules",
      { rules: [{ country: "IL", providers: ["cardcom"] }], default: ["paddle"] }],
    ["moveToCampaign", () => api.moveToCampaign(["a"], null), "POST", "/shorturls/campaign", { keys: ["a"], campaignId: null }],
    ["linkPreviews", () => api.linkPreviews(["a", "b"]), "GET", "/link-previews?keys=a%2Cb"],
    ["setPreviewAutoRefresh", () => api.setPreviewAutoRefresh("k", false), "PUT", "/shorturls/k/preview", { autoRefresh: false }],
    ["attachLandingPage", () => api.attachLandingPage("k", null), "PUT", "/shorturls/k/landingpage", { landingPageId: null }],
    ["auditLog org", () => api.auditLog("o", { action: "x", limit: 50, cursor: "", actor: undefined } as never), "GET", "/organizations/o/audit?action=x&limit=50"],
    ["auditLog platform", () => api.auditLog(null, {} as never), "GET", "/audit?"],
    ["referralTerms", () => api.referralTerms("o 2"), "GET", "/referral-bonus?orgId=o%202"],
    ["listReferrals", () => api.listReferrals(), "GET", "/referrals"],
    ["contestLeaderboard", () => api.contestLeaderboard("month" as never, "IL"), "GET", "/referral-contests/leaderboard?period=month&country=IL"],
    ["auditArchives", () => api.auditArchives("o"), "GET", "/audit/archives?org=o"],
    ["adminPayments", () => api.adminPayments({ status: "paid", limit: 10 } as never), "GET", "/admin/payments?status=paid&limit=10"],
    ["attachShortURLRouter", () => api.attachShortURLRouter("k/1", "r"), "PUT", "/shorturls/k%2F1/router", { routerId: "r" }],
  ];

  it.each(cases)("%s", async (_name, call, method, path, body) => {
    await call();
    expect(last().method).toBe(method);
    expect(last().path).toBe(path);
    if (body !== undefined) expect(last().body).toEqual(body);
  });

  it("builds the inbox and requests queries from the set fields only", async () => {
    await api.inbox();
    expect(last().path).toBe("/inbox");
    await api.inbox({ unread: true, severity: "warn", before: "b", limit: 20 } as never);
    expect(Object.fromEntries(query())).toEqual({ unread: "true", severity: "warn", before: "b", limit: "20" });
    await api.requests();
    expect(last().path).toBe("/requests");
    await api.requests({ box: "mine", status: "open", type: "plan", limit: 5, offset: 10 } as never);
    expect(Object.fromEntries(query())).toEqual({ box: "mine", status: "open", type: "plan", limit: "5", offset: "10" });
    await api.notificationDeliveries("s");
    expect(last().path).toBe("/notifications/subscriptions/s/deliveries");
    await api.notificationDeliveries("s", "failed", "c");
    expect(Object.fromEntries(query())).toEqual({ status: "failed", before: "c" });
  });

  it("unwraps counts and mute keys", async () => {
    stub(() => json({ count: 4, keys: ["a"] }));
    expect(await api.inboxUnreadCount()).toBe(4);
    expect(await api.inboxMutes()).toEqual(["a"]);
  });

  it("scopes summaries: platform drops the org header", async () => {
    await api.statsSummary({ from: "a", to: "b", tz: "UTC", platform: true, campaign: "c", keys: ["k1", "k2"], top: 5 });
    expect(Object.fromEntries(query())).toEqual({ from: "a", to: "b", tz: "UTC", platform: "1", campaign: "c", keys: "k1,k2", top: "5" });
    expect(last().headers["X-Org-Id"]).toBeUndefined();
    await api.statsSummary({ from: "a", to: "b", tz: "UTC", orgId: "o9" });
    expect(last().headers["X-Org-Id"]).toBe("o9");
    await api.statsLive({ platform: true, campaign: "c", keys: ["k"] });
    expect(Object.fromEntries(query())).toEqual({ platform: "1", campaign: "c", keys: "k" });
    await api.statsDecay({ from: "a", to: "b", tz: "UTC", platform: true, campaign: "c", keys: ["k"] });
    expect(query().get("platform")).toBe("1");
    await api.flowReport("router" as never, "r/1", { from: "a", to: "b", tz: "UTC", campaign: "none" });
    expect(last().path.startsWith("/stats/flows/router/r%2F1?")).toBe(true);
    expect(query().get("campaign")).toBe("none");
  });

  it("builds audit stats with repeated filters and options", async () => {
    await api.auditStats("o", { from: "a", to: "b", tz: "UTC", filters: ["method:POST", "status:4xx"], series: "path", seriesTop: 3, compare: true } as never);
    expect(last().path.startsWith("/organizations/o/audit/stats?")).toBe(true);
    expect(query().getAll("filter")).toEqual(["method:POST", "status:4xx"]);
    expect(query().get("compare")).toBe("previous");
    await api.auditStats(null, { from: "a", to: "b", tz: "UTC" } as never);
    expect(last().path).toBe("/audit/stats?from=a&to=b&tz=UTC");
  });

  it("gives the import template URL", () => {
    expect(api.importTemplateUrl()).toBe(`${BASE}/shorturls/import/template`);
  });
});

describe("downloads", () => {
  // Reads a downloaded blob. Under jsdom the Blob may be jsdom's own, which has no .text() (browsers'
  // and Node's do), so fall back to FileReader.
  const blobText = (b: Blob): Promise<string> =>
    typeof b.text === "function"
      ? b.text()
      : new Promise((resolve, reject) => {
          const fr = new FileReader();
          fr.onload = () => resolve(String(fr.result));
          fr.onerror = () => reject(fr.error);
          fr.readAsText(b);
        });
  const file = (name?: string, status = 200) => () =>
    status === 200
      ? new Response("a,b\n", { status, headers: name ? { "Content-Disposition": `attachment; filename="${name}"` } : {} })
      : json({ error: "nope" }, status);

  it("statsExport names the file from the server or by format, and sends no org for the platform", async () => {
    stub(file("clicks.csv"));
    const r = await api.statsExport({ from: "a", to: "b", tz: "UTC", keys: ["k"], campaign: "c" }, "csv", "clicks" as never);
    expect(r.name).toBe("clicks.csv");
    expect(await blobText(r.blob)).toBe("a,b\n");
    expect(Object.fromEntries(query())).toEqual({ from: "a", to: "b", tz: "UTC", format: "csv", table: "clicks", campaign: "c", keys: "k" });
    expect(last().headers).toEqual({ Authorization: "Bearer tok", "X-Org-Id": "org1" });
    stub(file());
    const z = await api.statsExport({ from: "a", to: "b", tz: "UTC", platform: true }, "zip");
    expect(z.name).toBe("lnkby-stats.zip");
    expect(last().headers["X-Org-Id"]).toBeUndefined();
  });

  it("every export maps a failure to an ApiError with the server's message", async () => {
    stub(file(undefined, 403));
    const p = { from: "a", to: "b", tz: "UTC" };
    for (const call of [
      () => api.statsExport(p, "json"),
      () => api.pageSubmissionsCSV("p"),
      () => api.flowCSV("page" as never, "x", p),
      () => api.auditExport(null, {} as never),
      () => api.adminPaymentsExport({} as never),
      () => api.auditArchiveDownload({ id: "f" } as never),
    ]) {
      await expect(call()).rejects.toMatchObject({ status: 403, message: "nope" });
    }
    stub(() => new Response("<html>", { status: 500 }));
    await expect(api.pageSubmissionsCSV("p")).rejects.toMatchObject({ status: 500, message: "Export failed." });
    await expect(api.auditArchiveDownload({ id: "f" } as never)).rejects.toMatchObject({ message: "Download failed." });
  });

  it("falls back to default file names", async () => {
    stub(file());
    expect((await api.pageSubmissionsCSV("p")).name).toBe("submissions.csv");
    expect(last().path).toBe("/landingpages/p/submissions?format=csv");
    expect((await api.flowCSV("router" as never, "r1", { from: "a", to: "b", tz: "UTC", campaign: "c" })).name).toBe("flow-router-r1.csv");
    expect(query().get("format")).toBe("csv");
    expect((await api.auditExport("o", {} as never)).name).toBe("lnkby-audit.csv");
    expect((await api.adminPaymentsExport({} as never)).name).toBe("lnkby-payments.csv");
  });

  it("drops paging from the audit and payments exports", async () => {
    stub(file("x.csv"));
    await api.auditExport("o", { action: "a", cursor: "c", offset: 5, limit: 50 } as never);
    expect(last().path).toBe("/organizations/o/audit?action=a&format=csv");
    expect(last().headers).toEqual({ Authorization: "Bearer tok" });
    await api.adminPaymentsExport({ status: "paid", limit: 10, offset: 20 } as never);
    expect(last().path).toBe("/admin/payments.csv?status=paid");
  });

  it("downloads an audit archive through the org route when given", async () => {
    stub(file());
    await api.auditArchiveDownload({ id: "2026-11" } as never, "o 1");
    expect(last().path).toBe("/organizations/o%201/audit/archives/2026-11/download");
    await api.auditArchiveDownload({ id: "2026-11" } as never);
    expect(last().path).toBe("/audit/archives/2026-11/download");
  });

  it("previewPage posts the template and returns HTML", async () => {
    stub(() => new Response("<h1>hi</h1>", { status: 200 }));
    expect(await api.previewPage("menu", { a: 1 }, "he", true)).toBe("<h1>hi</h1>");
    expect(last()).toMatchObject({ path: "/page-preview", method: "POST", body: { template: "menu", configuration: { a: 1 }, lang: "he", editing: true } });
    expect(last().headers["X-Org-Id"]).toBe("org1");
    stub(() => new Response("", { status: 400 }));
    await expect(api.previewPage("menu", {})).rejects.toMatchObject({ status: 400, message: "Preview failed." });
  });
});

describe("every endpoint", () => {
  // A sweep: each api function, called with placeholder arguments, makes one request under BASE with a
  // known method and doesn't throw while building it.
  const skip = new Set(["importTemplateUrl", "uploadImage", "uploadDocument", "uploadPreviewImage"]);
  const names = Object.keys(api).filter((n) => !skip.has(n));

  it.each(names)("%s", async (name) => {
    stub(() => json({ count: 0, keys: [], totals: {} }));
    const fn = (api as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>)[name];
    const args: unknown[] = Array.from({ length: Math.max(fn.length, 1) }, () => "x");
    const arg0 = ["inbox", "requests", "statsSummary", "statsLive", "statsDecay", "statsExport", "adminPayments", "adminPaymentsExport", "adminReferrals", "billingCheckout"].includes(name)
      ? { from: "a", to: "b", tz: "UTC" } : "x";
    args[0] = arg0;
    if (name === "auditLog" || name === "auditExport" || name === "auditStats") args[1] = { from: "a", to: "b", tz: "UTC" };
    if (name === "auditArchiveDownload") args[0] = { id: "f" };
    if (name === "claimShortURLs" || name === "linkPreviews") args[0] = ["k"];
    await fn(...args).catch(() => {});
    expect(calls.length).toBeGreaterThanOrEqual(1);
    expect(calls[0].url.startsWith(BASE + "/")).toBe(true);
    expect(["GET", "POST", "PUT", "PATCH", "DELETE"]).toContain(calls[0].method);
  });
});
