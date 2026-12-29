import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "./client";
import { localZone } from "../lib/period";

afterEach(() => vi.unstubAllGlobals());

// Captures the URL of every fetch and answers with an empty import report.
function stubFetch(): string[] {
  const urls: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    urls.push(url);
    return new Response(JSON.stringify({ dryRun: true, total: 0, ok: 0, created: 0, exists: 0, failed: 0, warnings: [], rows: [] }), { status: 200 });
  }));
  return urls;
}

describe("importShortURLs", () => {
  it("sends the browser's zone, so dates without one mean what the person typed", async () => {
    const urls = stubFetch();
    await api.importShortURLs("target\nhttps://a.example/\n", { dryRun: true, campaignId: "c1" });
    const q = new URL(urls[0], "http://x").searchParams;
    expect(q.get("tz")).toBe(localZone());
    expect(q.get("tz")).not.toBe("");
    expect(q.get("dryRun")).toBe("1");
    expect(q.get("campaignId")).toBe("c1");
  });

  it("sends the zone on the real run too", async () => {
    const urls = stubFetch();
    await api.importShortURLs("target\nhttps://a.example/\n", { dryRun: false });
    const q = new URL(urls[0], "http://x").searchParams;
    expect(q.get("tz")).toBe(localZone());
    expect(q.has("dryRun")).toBe(false);
  });
});

describe("uploadFile", () => {
  type Call = { url: string; method: string; headers: Record<string, string>; body: unknown };
  function stubServer(direct: boolean): Call[] {
    const calls: Call[] = [];
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
      calls.push({ url, method: init.method ?? "GET", headers: (init.headers ?? {}) as Record<string, string>, body: init.body });
      if (url.endsWith("/uploads")) {
        return new Response(JSON.stringify(direct
          ? { direct: true, id: "u1", url: "https://bucket.s3.example/uploads/staging/o/u1?sig=x", method: "PUT", headers: { "Content-Type": "image/png" } }
          : { direct: false }), { status: direct ? 201 : 200 });
      }
      if (url.startsWith("https://bucket.s3.example/")) return new Response("", { status: 200 });
      return new Response(JSON.stringify({ path: "/landingpages/images/o/x.png" }), { status: 201 });
    }));
    return calls;
  }
  const file = () => new File([new Uint8Array([1, 2, 3])], "logo.png", { type: "image/png" });

  it("PUTs straight to S3 with the presigned URL, then completes", async () => {
    const calls = stubServer(true);
    expect(await api.uploadImage(file())).toEqual({ path: "/landingpages/images/o/x.png" });
    expect(calls.map((c) => `${c.method} ${c.url.replace(/\?.*/, "")}`)).toEqual([
      "POST /api/uploads",
      "PUT https://bucket.s3.example/uploads/staging/o/u1",
      "POST /api/uploads/u1/complete",
    ]);
    expect(JSON.parse(calls[0].body as string)).toEqual({ purpose: "image", filename: "logo.png", size: 3, contentType: "image/png" });
    expect(calls[1].headers).toEqual({ "Content-Type": "image/png" });
    expect(calls[1].headers).not.toHaveProperty("Authorization");
  });

  it("posts the file to the API when the server has no direct uploads", async () => {
    const calls = stubServer(false);
    await api.uploadPreviewImage("abc", file());
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual(["POST /api/uploads", "POST /api/uploads/file?purpose=preview&ref=abc"]);
    expect(JSON.parse(calls[0].body as string)).toMatchObject({ purpose: "preview", ref: "abc" });
    expect(calls[1].body).toBeInstanceOf(FormData);
  });

  it("fails when S3 refuses the PUT", async () => {
    vi.stubGlobal("fetch", vi.fn(async (url: string) =>
      url.endsWith("/uploads") ? new Response(JSON.stringify({ direct: true, id: "u1", url: "https://bucket.s3.example/k", method: "PUT", headers: {} }), { status: 201 })
        : new Response("<Error/>", { status: 403 })));
    await expect(api.uploadImage(file())).rejects.toMatchObject({ status: 403 });
  });
});

describe("stats filters", () => {
  it("sends drill-down filters as repeated filter=dim:value on the summary, live and decay calls", async () => {
    const urls = stubFetch();
    const filters = { country: ["DE", "FR"], device: ["mobile"] };
    await api.statsSummary({ from: "2026-12-01", to: "2026-12-28", tz: "UTC", filters, series: "country", seriesTop: 5 });
    await api.statsLive({ keys: ["abc"], filters });
    await api.statsDecay({ from: "2026-12-01", to: "2026-12-28", tz: "UTC", maxAge: 30, filters });
    for (const u of urls) {
      expect(new URL(u, "http://x").searchParams.getAll("filter")).toEqual(["country:DE", "country:FR", "device:mobile"]);
    }
    const s = new URL(urls[0], "http://x").searchParams;
    expect(s.get("series")).toBe("country");
    expect(s.get("seriesTop")).toBe("5");
    expect(new URL(urls[1], "http://x").pathname).toMatch(/\/stats\/live$/);
    expect(new URL(urls[2], "http://x").searchParams.get("maxAge")).toBe("30");
    expect(new URL(urls[2], "http://x").searchParams.has("since")).toBe(false);
  });

  it("asks for a since-creation decay curve", async () => {
    const urls = stubFetch();
    await api.statsDecay({ from: "2026-12-01", to: "2026-12-28", tz: "UTC", since: "created" });
    expect(new URL(urls[0], "http://x").searchParams.get("since")).toBe("created");
  });
});

describe("statsTotals", () => {
  function answer(body: unknown) {
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify(body), { status: 200 })));
  }

  it("passes today's and this hour's counts through when the plan gives them", async () => {
    answer({ totals: { a: 9 }, today: { a: 3 }, hour: { a: 1 }, limits: { a: { day: { used: 3, limit: 5 } } } });
    expect(await api.statsTotals()).toEqual({ totals: { a: 9 }, today: { a: 3 }, hour: { a: 1 }, limits: { a: { day: { used: 3, limit: 5 } } } });
  });

  it("leaves out the periods the plan doesn't give, and fills missing maps", async () => {
    answer({ totals: { a: 9 }, today: { a: 3 } }); // statsLevel 2: no hour
    const r = await api.statsTotals();
    expect(r).toEqual({ totals: { a: 9 }, today: { a: 3 }, limits: {} });
    expect("hour" in r).toBe(false);
    answer({});
    expect(await api.statsTotals()).toEqual({ totals: {}, limits: {} });
  });
});

describe("list scope", () => {
  it("asks for every organization only when told to, on the lists and the Links totals", async () => {
    const urls = stubFetch();
    await api.listCampaigns();
    await api.listCampaigns(true);
    await api.listShortURLs(true);
    await api.listPages(true);
    await api.listRouters(true);
    await api.statsTotals();
    await api.statsTotals(true);
    const want = ["/campaigns", "/campaigns?scope=all", "/shorturls?scope=all", "/landingpages?scope=all", "/routers?scope=all", "/stats/totals", "/stats/totals?platform=1"];
    expect(urls).toHaveLength(want.length);
    urls.forEach((u, i) => expect(u.endsWith(want[i]), `${u} ends with ${want[i]}`).toBe(true));
  });
});

describe("resyncReferrals", () => {
  it("POSTs the re-sync and returns its counts", async () => {
    const calls: { url: string; method?: string }[] = [];
    const body = { organizations: 12, changed: 3, failed: 0 };
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit = {}) => {
      calls.push({ url, method: init.method });
      return new Response(JSON.stringify(body), { status: 200 });
    }));
    expect(await api.resyncReferrals()).toEqual(body);
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toMatch(/\/admin\/referrals\/resync$/);
    expect(calls[0].method).toBe("POST");
  });
});

describe("orgUsage", () => {
  it("asks for the organization's usage, with the campaign when given", async () => {
    const urls: string[] = [];
    const body = { orgId: "o1", meters: { maxCampaigns: { used: 2, plan: 5, bonus: 0, limit: 5 } }, nudgeThresholdPct: 0, isAdmin: true };
    vi.stubGlobal("fetch", vi.fn(async (url: string) => {
      urls.push(url);
      return new Response(JSON.stringify(body), { status: 200 });
    }));
    expect(await api.orgUsage("o1")).toEqual(body);
    await api.orgUsage("o1", "c 1");
    expect(urls[0]).toMatch(/\/organizations\/o1\/usage$/);
    expect(urls[1]).toMatch(/\/organizations\/o1\/usage\?campaign=c%201$/);
  });
});
