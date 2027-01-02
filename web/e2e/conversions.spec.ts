import { readFileSync } from "node:fs";
import type { APIRequestContext, Browser, Page } from "@playwright/test";
import { expect, signUp, skipTours, test, unique, users } from "./fixtures";

// Conversion tracking (docs/CONVERSIONS.md): the plan gate, the settings page and publishable keys, the link
// editor's toggle, lnk_cid on the redirect, leads and sales reported through the API, the Analytics panel with
// its CSV export, and lnkby.js reporting from a site of its own (unverified).

// A desktop browser's user agent: a click without one (or a bot's) gets no click id.
const CHROME_UA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";

// playwright.config.ts's baseURL, for the context beforeAll makes itself.
const appURL = `http://localhost:${Number(process.env.E2E_PORT || 8089)}`;

interface Auth { token: string; org: string }

/** The session token and active organization a saved storage state (or an open page) holds. */
function authOfState(path: string): Auth {
  const state = JSON.parse(readFileSync(path, "utf8")) as { origins: { localStorage: { name: string; value: string }[] }[] };
  const ls = state.origins.flatMap((o) => o.localStorage);
  const get = (n: string) => ls.find((x) => x.name === n)?.value ?? "";
  return { token: get("lnkby.token"), org: get("lnkby.orgId") };
}

async function authOfPage(page: Page): Promise<Auth> {
  await expect.poll(() => page.evaluate(() => localStorage.getItem("lnkby.orgId"))).toBeTruthy();
  return page.evaluate(() => ({ token: localStorage.getItem("lnkby.token") ?? "", org: localStorage.getItem("lnkby.orgId") ?? "" }));
}

const headers = (a: Auth) => ({ Authorization: `Bearer ${a.token}`, "X-Org-Id": a.org });

/** Clicks the short link like a browser would and returns the click id the redirect added (or null). */
async function clickId(request: APIRequestContext, key: string): Promise<string | null> {
  const res = await request.get(`/go/${key}`, { maxRedirects: 0, headers: { "User-Agent": CHROME_UA } });
  expect([301, 302, 307, 308]).toContain(res.status());
  return new URL(res.headers()["location"]).searchParams.get("lnk_cid");
}

test.describe("on the Free plan", () => {
  test.use({ storageState: users.user.state });

  test("conversion tracking is shown as not included", async ({ page, request, shorten }) => {
    await page.goto("/settings/conversions");
    await expect(page.getByRole("heading", { name: "Conversion tracking", level: 1 })).toBeVisible();
    await expect(page.getByText("Conversion tracking isn't included in your plan.")).toBeVisible();
    await expect(page.getByRole("link", { name: "See plans" })).toBeVisible();
    // "On" can't be picked, and there is no way to make a key or a setup snippet.
    await expect(page.getByLabel("Track new and inheriting links").locator("option[value=on]")).toHaveAttribute("disabled");
    await expect(page.getByRole("form", { name: "New key" })).toHaveCount(0);
    await expect(page.getByTestId("conv-snippet")).toHaveCount(0);

    // The link editor offers no "On" either.
    await page.goto("/");
    const key = await shorten(`https://example.com/${unique("free-conv")}`);
    const row = page.getByRole("row").filter({ hasText: key });
    await row.getByRole("button", { name: "Actions" }).click();
    await row.getByRole("button", { name: "Edit link" }).click();
    const tracking = page.getByLabel("Conversion tracking");
    await expect(tracking.locator("option[value=on]")).toHaveAttribute("disabled");
    await expect(tracking.locator("option[value=inherit]")).toHaveText("Organization default (off)");
    await expect(page.locator(".conv-control")).toContainText("Conversion tracking isn't included in your plan.");
    await page.getByRole("button", { name: "Cancel" }).click();

    // Analytics says so in its Conversions section (shown once the organization has a link).
    await page.goto("/analytics");
    const panel = page.getByRole("region", { name: "Conversions" });
    await expect(panel.getByText("Conversion tracking isn't included in your plan.")).toBeVisible();

    // And the API refuses both the setting and a reported conversion.
    const auth = authOfState(users.user.state);
    const put = await request.put(`/organizations/${auth.org}/conversion-settings`, { headers: headers(auth), data: { enabled: true, model: "last", windowDays: 90 } });
    expect(put.status()).toBe(403);
    const lead = await request.post("/track/lead", { headers: headers(auth), data: { customerId: unique("free") } });
    expect(lead.status()).toBe(403);
  });
});

// One fresh account on a plan with conversions (set by the superadmin), shared by the tests below in order:
// a signup per run, not per test (signup is rate-limited).
test.describe.serial("on a plan with conversions", () => {
  let state = "";
  let auth: Auth;

  test.beforeAll(async ({ browser }, info) => {
    state = info.outputPath("conversions-user.json");
    auth = await signUpEntitled(browser, state);
  });

  test.use({ storageState: async ({}, use) => use(state) });

  test("settings: model, window and publishable keys", async ({ page }) => {
    await page.goto("/settings/conversions");
    await expect(page.getByTestId("conv-usage")).toHaveText("0 of 25,000 conversions this month");
    await expect(page.getByText("Conversion tracking isn't included in your plan.")).toHaveCount(0);

    const attribution = page.getByRole("form", { name: "Attribution" });
    await attribution.getByLabel("Track new and inheriting links").selectOption("on");
    await attribution.getByLabel("Credit a conversion to").selectOption("first");
    // The browser itself refuses a window over 365 days (the input's max), so nothing is sent.
    await attribution.getByLabel("Attribution window, days").fill("400");
    await expect(attribution.getByLabel("Attribution window, days")).toHaveJSProperty("validity.rangeOverflow", true);
    await attribution.getByLabel("Attribution window, days").fill("30");
    await attribution.getByRole("button", { name: "Save" }).click();
    await expect(attribution.getByText("Saved.")).toBeVisible();

    await page.reload();
    await expect(attribution.getByLabel("Track new and inheriting links")).toHaveValue("on");
    await expect(attribution.getByLabel("Credit a conversion to")).toHaveValue("first");
    await expect(attribution.getByLabel("Attribution window, days")).toHaveValue("30");

    // A key needs an origin; a bad one is refused by the server.
    const form = page.getByRole("form", { name: "New key" });
    const name = unique("shop");
    await form.getByLabel("Key name").fill(name);
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(page.getByText("Add at least one allowed origin")).toBeVisible();
    await form.getByLabel("Allowed origins").fill("ftp://shop.example.test");
    await form.getByRole("button", { name: "Create key" }).click();
    await expect(page.locator(".err")).toContainText("is not an origin");
    await form.getByLabel("Allowed origins").fill("https://Shop.Example.test/");
    await form.getByRole("button", { name: "Create key" }).click();

    const row = page.getByRole("row").filter({ hasText: name });
    await expect(row).toHaveCount(1);
    await expect(row).toContainText("https://shop.example.test"); // normalized
    await expect(row).toContainText("Active");
    await expect(row).toContainText("never");
    const key = (await row.locator("code").textContent())!;
    expect(key).toMatch(/^lnkpk_\w{24}$/);
    await expect(page.getByTestId("conv-snippet")).toContainText(`data-key="${key}" data-days="30"`);

    // Edit its origins.
    await row.getByRole("button", { name: "Edit" }).click();
    const edit = page.getByRole("form", { name: "Edit key" });
    await edit.getByLabel("Allowed origins").fill("https://shop.example.test\nhttps://www.shop.example.test");
    await edit.getByRole("button", { name: "Save" }).click();
    await expect(edit).toHaveCount(0);
    await expect(row).toContainText("https://shop.example.test, https://www.shop.example.test");

    // Rotate: a new key with the same origins; the old one works for another 24 hours.
    await row.getByRole("button", { name: "Rotate" }).click();
    await page.getByRole("alertdialog", { name: `Rotate “${name}”?` }).getByRole("button", { name: "Rotate" }).click();
    const rows = page.getByRole("row").filter({ hasText: name });
    await expect(rows).toHaveCount(2);
    const old = rows.filter({ hasText: key });
    await expect(old).toContainText("Works until");
    await expect(old.getByRole("button", { name: "Rotate" })).toHaveCount(0);
    const fresh = rows.filter({ hasNotText: key });
    await expect(fresh).toContainText("Active");
    await expect(fresh).toContainText("https://www.shop.example.test");

    // Revoke the old one: it stops at once.
    await old.getByRole("button", { name: "Revoke" }).click();
    await page.getByRole("alertdialog", { name: `Revoke “${name}”?` }).getByRole("button", { name: "Revoke" }).click();
    await expect(old).toContainText("Revoked");
    await expect(old.getByRole("button")).toHaveCount(0);
    const res = await page.request.post(`/track/browser/${key}`, { headers: { Origin: "https://shop.example.test" }, data: { eventName: "signup" } });
    expect(res.status()).toBe(401);
  });

  test("a tracked link's lead and sale show in Analytics and the export", async ({ page, request }) => {
    // Tracking off by default for the organization, on for this one link in the link editor.
    const off = await request.put(`/organizations/${auth.org}/conversion-settings`, { headers: headers(auth), data: { enabled: false, model: "last", windowDays: 90 } });
    expect(off.status()).toBe(200);

    const target = `https://example.com/${unique("conv")}?ref=e2e`;
    await page.goto("/");
    await page.getByRole("textbox", { name: "URL to shorten" }).fill(target);
    await page.getByRole("button", { name: "Shorten" }).click();
    const row = page.getByRole("row").filter({ hasText: target });
    const href = await row.getByRole("link").first().getAttribute("href");
    const key = href!.split("/go/")[1];

    expect(await clickId(request, key)).toBeNull(); // the organization default is off

    await row.getByRole("button", { name: "Actions" }).click();
    await row.getByRole("button", { name: "Edit link" }).click();
    const tracking = page.getByLabel("Conversion tracking");
    await expect(tracking.locator("option[value=inherit]")).toHaveText("Organization default (off)");
    await tracking.selectOption("on");
    await page.getByRole("button", { name: "Save", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Edit link" })).toHaveCount(0);

    // The redirect keeps the target's own query and appends the click id.
    const res = await request.get(`/go/${key}`, { maxRedirects: 0, headers: { "User-Agent": CHROME_UA } });
    const location = new URL(res.headers()["location"]);
    expect(location.searchParams.get("ref")).toBe("e2e");
    const cid = location.searchParams.get("lnk_cid");
    expect(cid).toMatch(/^[0-9A-Za-z]{1,11}$/);
    // A bot's click gets none.
    const bot = await request.get(`/go/${key}`, { maxRedirects: 0, headers: { "User-Agent": "Googlebot/2.1 (+http://www.google.com/bot.html)" } });
    expect(new URL(bot.headers()["location"]).searchParams.get("lnk_cid")).toBeNull();

    // The lead, as the signed-in member: attaches the customer to the click.
    const customer = unique("cust");
    const lead = await request.post("/track/lead", { headers: headers(auth), data: { clickId: cid, customerId: customer, eventName: "signup" } });
    expect(lead.status(), await lead.text()).toBe(201);
    expect(await lead.json()).toMatchObject({ type: "lead", attributed: true, key, clickId: cid, verified: true });
    const again = await request.post("/track/lead", { headers: headers(auth), data: { clickId: cid, customerId: customer, eventName: "signup" } });
    expect(again.status()).toBe(200);
    expect(await again.json()).toMatchObject({ duplicate: true });
    // An unknown field is refused, so a typo can't lose data.
    const typo = await request.post("/track/lead", { headers: headers(auth), data: { click_id: cid } });
    expect(typo.status()).toBe(400);

    // The sale, with an API token made on the API tokens screen, credited through the customer alone.
    await page.goto("/api-tokens");
    await page.getByLabel("Token name").locator("input").fill(unique("shop-backend"));
    await page.getByRole("button", { name: "Create token" }).click();
    const token = (await page.getByRole("status").locator("code").textContent())!;
    expect(token).toMatch(/^lnk_/);
    const invoice = unique("INV");
    const sale = await request.post("/track/sale", {
      headers: { Authorization: `Bearer ${token}` },
      data: { customerId: customer, amount: 4999, currency: "usd", invoiceId: invoice },
    });
    expect(sale.status(), await sale.text()).toBe(201);
    expect(await sale.json()).toMatchObject({ type: "sale", attributed: true, key, verified: true });
    const refund = await request.post("/track/refund", { headers: { Authorization: `Bearer ${token}` }, data: { invoiceId: invoice, refundId: "r1", amount: 999 } });
    expect(refund.status(), await refund.text()).toBe(201);
    const tooMuch = await request.post("/track/refund", { headers: { Authorization: `Bearer ${token}` }, data: { invoiceId: invoice, refundId: "r2", amount: 5000 } });
    expect(tooMuch.status()).toBe(400);

    // The link's analytics: 1 human click → 1 lead → 1 sale, $40 net after the refund.
    await page.goto(`/analytics/${key}`);
    const panel = page.getByRole("region", { name: "Conversions" });
    const funnel = panel.getByRole("list", { name: "Funnel" });
    const tile = (label: string) => funnel.getByRole("listitem").filter({ has: page.getByText(label, { exact: true }) });
    await expect(tile("Clicks")).toContainText("Clicks2");
    await expect(tile("Leads")).toContainText("Leads150% of clicks");
    await expect(tile("Sales")).toContainText("Sales150% of clicks");
    await expect(tile("Revenue")).toHaveText("Revenue$401 refund");

    // The organization's analytics break it down by link.
    await page.goto("/analytics");
    const orgPanel = page.getByRole("region", { name: "Conversions" });
    const byLink = orgPanel.getByRole("table", { name: "Conversions by link" });
    await expect(byLink.getByRole("row").filter({ hasText: key })).toContainText("$40");
    await orgPanel.getByRole("button", { name: "Device" }).click();
    await expect(orgPanel.getByRole("table", { name: "Conversions by device" })).toBeVisible();

    // The CSV export: one row per conversion, the customer never in it.
    const download = page.waitForEvent("download");
    await orgPanel.getByRole("button", { name: "Export CSV" }).click();
    const file = await download;
    expect(file.suggestedFilename()).toMatch(/^lnkby-conversions_\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}\.csv$/);
    const csv = readFileSync((await file.path())!, "utf8");
    const lines = csv.trim().split(/\r?\n/);
    expect(lines.filter((l) => l.includes(invoice))).toHaveLength(2); // the sale and its refund
    expect(lines.some((l) => l.includes("signup") && l.includes(key))).toBe(true);
    expect(csv).not.toContain(customer);

    // The settings page counts them against the plan: the lead, the sale and the refund.
    await page.goto("/settings/conversions");
    await expect(page.getByTestId("conv-usage")).toHaveText("3 of 25,000 conversions this month");

    await request.delete(`/shorturls/${key}`, { headers: headers(auth) });
  });

  test("lnkby.js on the customer's site reports an unverified lead", async ({ page, request, baseURL }) => {
    const on = await request.put(`/organizations/${auth.org}/conversion-settings`, { headers: headers(auth), data: { enabled: true, model: "last", windowDays: 90 } });
    expect(on.status()).toBe(200);
    const created = await request.post("/shorturls", { headers: headers(auth), data: { target: `https://example.com/${unique("site")}` } });
    expect(created.status(), await created.text()).toBe(201);
    const { key } = (await created.json()) as { key: string };

    // The "shop": another origin (127.0.0.1 instead of localhost), served by the test itself.
    const shop = baseURL!.replace("localhost", "127.0.0.1");
    const keyRes = await request.post(`/organizations/${auth.org}/conversion-keys`, { headers: headers(auth), data: { name: unique("site"), allowedOrigins: [shop] } });
    expect(keyRes.status(), await keyRes.text()).toBe(201);
    const pk = ((await keyRes.json()) as { key: string }).key;
    await page.route(`${shop}/**`, (route) =>
      route.fulfill({
        contentType: "text/html",
        body: `<!doctype html><html><head><title>Shop</title><script src="${baseURL}/lnkby.js" data-key="${pk}" data-days="7"></script></head><body>Shop</body></html>`,
      }),
    );

    // A page the test serves has no address, so Chromium counts it as public and asks before it may reach
    // localhost (Local Network Access); a real shop on the internet reaching api.lnk.by isn't asked.
    await page.context().grantPermissions(["local-network-access"], { origin: shop });

    const cid = await clickId(request, key); // tracked through the organization default
    expect(cid).toBeTruthy();
    await page.goto(`${shop}/landing?lnk_cid=${cid}`);
    await expect.poll(() => page.evaluate(() => (window as unknown as { lnkby?: { clickId(): string | null } }).lnkby?.clickId())).toBe(cid);
    const cookie = (await page.context().cookies(shop)).find((c) => c.name === "lnk_cid");
    expect(cookie?.value).toBe(cid);

    // Another page of the site, without the parameter: the cookie carries the click.
    await page.goto(`${shop}/thanks`);
    const answer = await page.evaluate(() =>
      (window as unknown as { lnkby: { track(e: string, o: object): Promise<Record<string, unknown>> } }).lnkby.track("signup", { customerId: "browser-1" }),
    );
    expect(answer).toMatchObject({ ok: true, status: 201, type: "lead", attributed: true, key, clickId: cid, verified: false });

    // A page on an origin the key doesn't allow is refused (and gets no CORS answer).
    const other = await request.post(`/track/browser/${pk}`, { headers: { Origin: "https://evil.example.test" }, data: { eventName: "signup" } });
    expect(other.status()).toBe(403);
    expect(other.headers()["access-control-allow-origin"]).toBeUndefined();

    // Analytics counts it apart as unverified.
    await page.goto(`/analytics/${key}`);
    const panel = page.getByRole("region", { name: "Conversions" });
    await expect(panel.getByText("1 of these was reported by a browser (unverified).")).toBeVisible();
    // One link: broken down by campaign first, there is no link breakdown.
    await expect(panel.getByRole("button", { name: "Campaign" })).toHaveAttribute("aria-pressed", "true");
    await expect(panel.getByRole("button", { name: "Link", exact: true })).toHaveCount(0);

    await request.delete(`/shorturls/${key}`, { headers: headers(auth) });
  });
});

/**
 * Signs up a new account, has the superadmin put its organization on Pro (plan 2: 25,000 conversions a
 * month), and saves its session to statePath.
 */
async function signUpEntitled(browser: Browser, statePath: string): Promise<Auth> {
  const email = `${unique("conv")}@example.test`;
  const context = await browser.newContext({ baseURL: appURL, locale: "en-US", timezoneId: "UTC" });
  const page = await context.newPage();
  await signUp(page, email, "Conversions");
  await page.getByRole("button", { name: "Skip tour" }).click();
  await skipTours(page, email);
  const auth = await authOfPage(page);
  const admin = authOfState(users.admin.state);
  const res = await context.request.put(`/organizations/${auth.org}/plan`, { headers: { Authorization: `Bearer ${admin.token}` }, data: { plan: 2 } });
  expect(res.status(), await res.text()).toBe(200);
  await context.storageState({ path: statePath });
  await context.close();
  return auth;
}
