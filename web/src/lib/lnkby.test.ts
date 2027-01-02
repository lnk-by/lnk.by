// @vitest-environment jsdom
// The conversion-tracking script the API serves (shared/httpapi/lnkby.js), run in jsdom as a site would load it.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import code from "../../../shared/httpapi/lnkby.js?raw";


type Lnkby = {
  track: (name: string, opts?: Record<string, unknown>) => Promise<Record<string, unknown>>;
  clickId: () => string | null;
  version: string;
  push: (call: unknown[]) => unknown;
};
const w = window as unknown as { lnkby?: Lnkby | unknown[]; fetch: typeof fetch };

let jar: Record<string, string>;
let writes: string[];

// load runs the script as <script src=".../lnkby.js" data-…> on a page at path.
function load(path: string, attrs: Record<string, string> = { "data-key": "lnkpk_test" }, src = "https://api.lnk.test/lnkby.js") {
  window.history.replaceState(null, "", path);
  document.querySelectorAll("script").forEach((s) => s.remove());
  const s = document.createElement("script");
  s.setAttribute("src", src);
  for (const [k, v] of Object.entries(attrs)) s.setAttribute(k, v);
  document.head.appendChild(s);
  new Function(code)();
  return w.lnkby as Lnkby;
}

beforeEach(() => {
  jar = {};
  writes = [];
  Object.defineProperty(document, "cookie", {
    configurable: true,
    get: () => Object.entries(jar).map(([k, v]) => `${k}=${v}`).join("; "),
    set: (c: string) => {
      writes.push(c);
      const [pair] = c.split(";");
      const eq = pair.indexOf("=");
      jar[pair.slice(0, eq)] = pair.slice(eq + 1);
    },
  });
  delete w.lnkby;
});
afterEach(() => {
  vi.restoreAllMocks();
});

const okFetch = () => vi.fn(async () => new Response(JSON.stringify({ id: "e1", type: "lead", verified: false }), { status: 201, headers: { "Content-Type": "application/json" } }));

describe("lnkby.js", () => {
  it("keeps the lnk_cid of the landing URL in a first-party cookie for the window", () => {
    const l = load("/pricing?utm_source=x&lnk_cid=Ab12Cd34Ef5", { "data-key": "lnkpk_test", "data-days": "30" });
    expect(writes).toHaveLength(1);
    expect(writes[0]).toBe("lnk_cid=Ab12Cd34Ef5; Max-Age=2592000; Path=/; SameSite=Lax");
    expect(l.clickId()).toBe("Ab12Cd34Ef5");
    expect(l.version).toBe("1");
  });

  it("defaults to 90 days, adds the cookie domain, and ignores malformed ids", () => {
    load("/?lnk_cid=Zz9", { "data-key": "k", "data-days": "9999", "data-domain": ".shop.test" });
    expect(writes[0]).toBe("lnk_cid=Zz9; Max-Age=7776000; Path=/; SameSite=Lax; Domain=.shop.test");
    writes = [];
    const l = load("/?lnk_cid=" + encodeURIComponent("<script>"));
    expect(writes).toHaveLength(0);
    expect(l.clickId()).toBe("Zz9"); // the earlier click stays
  });

  it("a page without the parameter keeps the stored click id", () => {
    jar.lnk_cid = "Old1";
    const l = load("/checkout");
    expect(writes).toHaveLength(0);
    expect(l.clickId()).toBe("Old1");
  });

  it("track() posts a lead with the click id to the browser endpoint of the script's origin", async () => {
    const f = okFetch();
    w.fetch = f as unknown as typeof fetch;
    const l = load("/?lnk_cid=Cid1");
    const res = await l.track("signup", { customerId: 42 });
    expect(res).toMatchObject({ ok: true, status: 201, verified: false });
    expect(f).toHaveBeenCalledTimes(1);
    const [url, init] = f.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("https://api.lnk.test/track/browser/lnkpk_test");
    expect(init).toMatchObject({ method: "POST", mode: "cors", credentials: "omit", keepalive: true });
    expect(JSON.parse(init.body as string)).toEqual({ eventName: "signup", clickId: "Cid1", customerId: "42", type: "lead" });
  });

  it("an API served under a path keeps the path", async () => {
    const f = okFetch();
    w.fetch = f as unknown as typeof fetch;
    const l = load("/", { "data-key": "lnkpk_p" }, "https://app.lnk.test/api/lnkby.js?v=1");
    await l.track("signup");
    expect((f.mock.calls[0] as unknown as [string])[0]).toBe("https://app.lnk.test/api/track/browser/lnkpk_p");
  });

  it("track() with an amount is a sale; data-api overrides the base", async () => {
    const f = okFetch();
    w.fetch = f as unknown as typeof fetch;
    const l = load("/thanks", { "data-key": "lnkpk_x", "data-api": "https://api.other.test/" });
    await l.track("purchase", { customerId: "u1", amount: 49.99 * 100, currency: "eur", invoiceId: 1001 });
    const [url, init] = f.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("https://api.other.test/track/browser/lnkpk_x");
    expect(JSON.parse(init.body as string)).toEqual({ eventName: "purchase", customerId: "u1", amount: 4999, currency: "EUR", invoiceId: "1001", type: "sale" });
  });

  it("runs calls queued before it loaded, and reports failures instead of throwing", async () => {
    const f = vi.fn(async () => { throw new TypeError("offline"); });
    w.fetch = f as unknown as typeof fetch;
    w.lnkby = [["track", "signup", { customerId: "q" }]];
    const l = load("/");
    expect(f).toHaveBeenCalledTimes(1);
    await expect(l.track("x")).resolves.toMatchObject({ ok: false, status: 0 });
  });

  it("without a key it doesn't call the API", async () => {
    const f = okFetch();
    w.fetch = f as unknown as typeof fetch;
    const l = load("/", {});
    await expect(l.track("signup")).resolves.toMatchObject({ ok: false });
    expect(f).not.toHaveBeenCalled();
  });
});
