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
