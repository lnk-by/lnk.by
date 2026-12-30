import { expect, test, users } from "./fixtures";

// Every screen in the menu opens without an error: catches a screen that crashes on load, a broken
// API call or a missing translation key, at a fraction of a full test per screen.
const userScreens: [string, RegExp][] = [
  ["/", /Links/],
  ["/analytics", /Analytics/],
  ["/analytics/flows", /Flow/],
  ["/pages", /Pages/],
  ["/campaigns", /Campaigns/],
  ["/organizations", /Organization/],
  ["/plan", /Plan/],
  ["/referrals", /Referral/],
  ["/api-tokens", /API tokens/],
  ["/settings", /Settings/],
  ["/settings/notifications", /Notifications/],
  ["/inbox", /Inbox/],
  ["/requests", /Requests/],
  ["/protections", /protection/i],
  ["/audit", /Audit/],
];

const adminScreens: [string, RegExp][] = [
  ["/admin/users", /Moderation/],
  ["/admin/plans", /Plan catalog/],
  ["/admin/safety", /Safety review/],
  ["/admin/settings", /settings/i],
  ["/admin/audit", /Platform audit log/],
  ["/admin/payments", /Payments/],
  ["/admin/referrals", /Referral/],
];

test.describe("member screens", () => {
  test.use({ storageState: users.user.state });
  for (const [path, heading] of userScreens) {
    test(`opens ${path}`, async ({ page }) => {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toHaveText(heading);
      await page.waitForLoadState("networkidle");
    });
  }
});

test.describe("superadmin screens", () => {
  test.use({ storageState: users.admin.state });
  for (const [path, heading] of adminScreens) {
    test(`opens ${path}`, async ({ page }) => {
      await page.goto(path);
      await expect(page.getByRole("heading", { level: 1 })).toHaveText(heading);
      await page.waitForLoadState("networkidle");
    });
  }

  test("a member cannot open the superadmin console", async ({ browser }) => {
    const ctx = await browser.newContext({ storageState: users.user.state });
    const page = await ctx.newPage();
    await page.goto("/admin/users");
    // The screen asks the API, which refuses (403); the message replaces the console then.
    await expect(page.getByText("This page is for platform superadmins only.")).toBeVisible({ timeout: 20_000 });
    await expect(page.getByRole("heading", { name: "Moderation" })).toHaveCount(0);
    await ctx.close();
  });
});
