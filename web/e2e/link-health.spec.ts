import { readFileSync } from "node:fs";
import { expect, signUp, skipTours, test, unique, users } from "./fixtures";
import { baseURL } from "../playwright.config";

// Link health monitoring and failover (docs/LINK_HEALTH.md), end to end: a fresh organization on the Free
// plan sees the hint, a superadmin moves it to Starter (3 monitored hosts), the create form takes a slot,
// the checker (fast settings in shared/test/e2eserver) finds the page missing on this very server, and the
// redirect sends visitors to the backup — or shows the "temporarily unavailable" page.

/** The superadmin's API token, from the session auth.setup.ts saved. */
function adminToken(): string {
  const state = JSON.parse(readFileSync(users.admin.state, "utf8")) as { origins: { localStorage: { name: string; value: string }[] }[] };
  for (const o of state.origins) for (const kv of o.localStorage) if (kv.name === "lnkby.token") return kv.value;
  throw new Error("no admin token in " + users.admin.state);
}

test("monitoring a host, a broken link fails over to its backup, then to the unavailable page", async ({ browser, request }) => {
  test.setTimeout(90_000);
  const ctx = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  const page = await ctx.newPage();
  const email = `${unique("health")}@example.test`;
  await signUp(page, email, "Health Tester");
  await skipTours(page, email);
  await page.reload();
  const host = new URL(baseURL).hostname; // this server: internal targets are allowed in e2e
  const target = `${baseURL}/missing-${unique("page")}`; // a 404 on this server (an API path)
  const backup = `${baseURL}/config`; // a 200 on this server (to GET; HEAD is a 404 there, like many servers)

  // Free: the create form only hints at monitoring
  await page.getByRole("textbox", { name: "URL to shorten" }).fill(target);
  await expect(page.getByTestId("lh-create")).toContainText("Link monitoring comes with paid plans");

  // a superadmin moves the organization to Starter
  const auth = await page.evaluate(() => ({ token: localStorage.getItem("lnkby.token")!, org: localStorage.getItem("lnkby.orgId")! }));
  expect(auth.org).toBeTruthy();
  const res = await request.put(`/organizations/${auth.org}/plan`, { data: { plan: 1 }, headers: { Authorization: `Bearer ${adminToken()}` } });
  expect(res.status(), await res.text()).toBe(200);

  const headers = { Authorization: `Bearer ${auth.token}`, "X-Org-Id": auth.org };
  let key = "";
  try {
    // the create form now offers the slot; shorten with it checked
    await page.reload();
    await page.getByRole("textbox", { name: "URL to shorten" }).fill(target);
    await expect(page.getByTestId("lh-create")).toContainText(`Monitor ${host} and alert me when this link breaks`);
    await page.getByTestId("lh-create").getByRole("checkbox").check();
    await page.getByRole("button", { name: "Shorten" }).click();
    const href = await page.getByRole("row").filter({ hasText: target }).getByRole("link").first().getAttribute("href");
    key = href!.split("/go/")[1];

    // the Monitored hosts page shows the slot
    await page.goto("/monitoring");
    await expect(page.getByTestId("health-quota")).toContainText("1 of 3 monitored hosts");
    await expect(page.getByTestId(`host-${host}`)).toContainText("Monitored");

    // a backup URL in the link editor
    await page.goto("/");
    await page.getByRole("row").filter({ hasText: target }).getByRole("button", { name: "Actions" }).click();
    await page.getByRole("button", { name: "Edit link" }).click();
    const section = page.getByTestId("link-health");
    await expect(section).toContainText(`${host} is monitored`);
    await section.getByRole("button", { name: "+ Add backup URL" }).click();
    await section.getByLabel("Backup URL 1").fill(backup);
    await section.getByRole("button", { name: "Save monitoring" }).click();
    await expect(section).toContainText("Saved");

    // the checker finds the page missing: the redirect goes to the backup
    await expect
      .poll(async () => (await request.get(`/go/${key}`, { maxRedirects: 0 })).headers()["location"], { timeout: 45_000, intervals: [1000] })
      .toBe(backup);
    const health = await (await request.get(`/shorturls/${key}/health`, { headers })).json();
    expect(health.status.status).toBe("down");
    expect(health.status.cause).toBe("gone");

    // the Links list marks it broken, and the "Broken links" filter keeps it
    await page.goto("/");
    await expect(page.getByTestId(`health-${key}`)).toHaveText("🛑");
    const status = page.locator("select.filter-select").filter({ hasText: "Any status" });
    await status.selectOption("broken");
    await expect(page.getByRole("row").filter({ hasText: target })).toHaveCount(1);
    await status.selectOption("");

    // no backup, the unavailable page instead: 503 with Retry-After
    const put = await request.put(`/shorturls/${key}/health`, { data: { backups: [], unavailablePage: true }, headers });
    expect(put.status(), await put.text()).toBe(200);
    const down = await request.get(`/go/${key}`, { maxRedirects: 0, headers: { Accept: "text/html" } });
    expect(down.status()).toBe(503);
    expect(down.headers()["retry-after"]).toBe("300");
    expect(await down.text()).toContain("This page is temporarily unavailable");

    // stop monitoring
    expect((await request.delete(`/monitoring/hosts/${host}`, { headers })).status()).toBe(204);
  } finally {
    // a failed attempt must not leave a sponsor of this host behind for the retry
    await request.delete(`/monitoring/hosts/${host}`, { headers });
    if (key) await request.delete(`/shorturls/${key}`, { headers });
    await ctx.close();
  }
});
