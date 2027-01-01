import { expect, signUp, skipTours, test, unique, users } from "./fixtures";

// The Cities card on Analytics (docs/ANALYTICS.md, "Cities"): an upsell without the plan's cityStats, and
// for an entitled organization a note when the server has no City database (the launcher starts the server
// without one: GEOIP_DB points nowhere).

const UPSELL = "See which cities your clicks come from on a higher plan";
const NO_CITY_DB = "This server's GeoIP database has no cities. An administrator can install a City database.";

test.describe("Free plan", () => {
  test.use({ storageState: users.user.state });

  test("the Cities card is locked behind an upgrade", async ({ page, shorten }) => {
    // Analytics shows its cards once the organization has a link
    await page.goto("/");
    await shorten(`https://example.com/${unique("cities")}`);
    await page.goto("/analytics");
    await expect(page.getByRole("heading", { name: "Analytics", level: 1 })).toBeVisible();
    // Free is below the stats level of the geography cards: the Cities card is in the blurred,
    // locked section, with its own upgrade note and sample rows instead of data
    await expect(page.getByText(UPSELL)).toBeVisible();
    await expect(page.getByText("Tel Aviv", { exact: true }).first()).toBeVisible();
    await expect(page.getByText(NO_CITY_DB)).toHaveCount(0);
    await expect(page.getByText("No cities recorded in this period")).toHaveCount(0);
  });
});

test.describe("cityStats granted", () => {
  // A superadmin sees every card ungated, so this needs a member of an entitled organization: an account of
  // its own (the grant would change what the shared test user sees), granted cityStats in the superadmin
  // console's Organization limits.
  test("an entitled organization sees the Cities card, and why it is empty", async ({ page, browser, shorten }) => {
    const email = `${unique("cities")}@example.test`;
    await signUp(page, email, "City Watcher");
    await skipTours(page, email);
    await shorten(`https://example.com/${unique("cities")}`);
    const orgId = await page.evaluate(() => localStorage.getItem("lnkby.orgId"));
    expect(orgId).toBeTruthy();

    // before the grant: locked like any Free organization
    await page.goto("/analytics");
    await expect(page.getByText(UPSELL)).toBeVisible();

    const ctx = await browser.newContext({ storageState: users.admin.state });
    const admin = await ctx.newPage();
    await admin.goto("/admin/settings");
    const limits = admin.locator(".card").filter({ has: admin.getByRole("heading", { name: "Organization limits", exact: true }) });
    await limits.getByRole("combobox").selectOption(orgId!);
    await limits.getByRole("button", { name: "Edit limits" }).click();
    const dialog = admin.locator(".modal");
    await dialog.getByRole("checkbox", { name: "City statistics" }).check();
    await dialog.getByRole("button", { name: "Apply" }).click();
    await expect(dialog).toHaveCount(0);
    await ctx.close();

    await page.reload();
    await expect(page.getByRole("heading", { name: "Analytics", level: 1 })).toBeVisible();
    // below level 3 the granted card stands next to the referrers, unlocked (and once more in the blurred
    // level-3 teaser underneath, hence first())
    await expect(page.getByText("Cities", { exact: true }).first()).toBeVisible();
    await expect(page.getByText(NO_CITY_DB).first()).toBeVisible();
    await expect(page.getByText("No cities recorded in this period").first()).toBeVisible();
    await expect(page.getByText(UPSELL)).toHaveCount(0);
    // no database loaded: no licence attribution is due
    await expect(page.getByText(/GeoLite Data created by MaxMind|IP Geolocation by DB-IP/)).toHaveCount(0);
  });
});

// Cities by country and the world map (docs/ANALYTICS.md, "Cities"): the superadmin sees every card (stats
// level 3, cities). Clicks are placed with the test server's edge geo headers (shared/test/e2eserver).
test.describe("cities by country", () => {
  test.use({ storageState: users.admin.state });

  const human = {
    "User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36",
    Accept: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
  };
  const from = (country: string, region: string, city: string) => ({ ...human, "X-E2E-Country": country, "X-E2E-Region": region, "X-E2E-City": city });

  test("clicking a country shows only its cities and highlights it on the map", async ({ page, request, shorten }) => {
    await page.goto("/");
    const key = await shorten(`https://example.com/${unique("geo")}`);
    const visits: [Record<string, string>, number][] = [
      [from("IL", "Tel Aviv District", "Tel Aviv"), 3],
      [from("IL", "Haifa District", "Haifa"), 1],
      [from("FR", "Île-de-France", "Paris"), 2],
    ];
    for (const [headers, n] of visits) {
      for (let i = 0; i < n; i++) {
        const res = await request.get(`/go/${key}`, { maxRedirects: 0, headers });
        expect(res.status()).toBe(302);
      }
    }

    await page.goto(`/analytics/${key}`);
    const card = (title: string) => page.locator(".card").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
    const cities = card("Cities");
    const map = card("Clicks by country");
    // the clicks are recorded in the background: reload until the cities are in
    await expect(async () => {
      await page.reload();
      await expect(cities.getByRole("button", { name: /Paris/ })).toBeVisible({ timeout: 2000 });
    }).toPass({ timeout: 20000 });
    await expect(cities.getByRole("button", { name: /Tel Aviv/ })).toBeVisible();

    // the map is there, tinted by clicks (Israel the busiest), nothing highlighted yet
    await expect(map).toBeVisible();
    await expect(map.locator('path[id="IL"]')).toHaveClass(/heat-5/);
    await expect(map.locator('path[id="FR"]')).toHaveClass(/heat-\d/);
    await expect(map.locator("path.picked")).toHaveCount(0);

    // pick Israel in the Countries list: the cities are Israel's only, the header says so, the map outlines it
    await card("Countries").getByRole("button", { name: /Israel/ }).click();
    await expect(page).toHaveURL(/f=country%3AIL/);
    await expect(cities.getByRole("button", { name: /Paris/ })).toHaveCount(0);
    await expect(cities.getByRole("button", { name: /Haifa/ })).toBeVisible();
    await expect(cities.locator(".filter-chip")).toContainText("Israel");
    await expect(map.locator('path[id="IL"]')).toHaveClass(/picked/);

    // the × in the Cities header brings every country's cities back
    await cities.locator(".filter-chip").getByRole("button").click();
    await expect(cities.getByRole("button", { name: /Paris/ })).toBeVisible();
    await expect(map.locator("path.picked")).toHaveCount(0);

    // picking a city highlights its country on the map
    await cities.getByRole("button", { name: /Paris/ }).click();
    await expect(map.locator('path[id="FR"]')).toHaveClass(/picked/);
    await expect(map.locator('path[id="IL"]')).not.toHaveClass(/picked/);
  });
});
