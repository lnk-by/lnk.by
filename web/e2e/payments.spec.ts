import type { Page } from "@playwright/test";
import { expect, signUp, skipTours, test, unique, users } from "./fixtures";

// Payment providers (docs/BILLING.md, "Payment providers"). The browser tests' server configures no
// provider credentials, so only the fake provider ("Test payments") is configured and every billing
// country falls back to it.

/** The signed-in page's bearer token, for API calls a test makes around the UI. */
async function token(page: Page) {
  return page.evaluate(() => localStorage.getItem("lnkby.token"));
}

test.describe("System settings → Payment providers", () => {
  test.use({ storageState: users.admin.state });

  test("shows the seeded rules and provider statuses; an edited rule persists", async ({ page }) => {
    await page.goto("/admin/settings");
    const section = page.locator(".card").filter({ has: page.getByRole("heading", { name: "Payment providers", level: 2 }) });
    await expect(section).toBeVisible();

    // The rules are shared by every test: keep what was there and put it back whatever happens.
    const auth = { Authorization: `Bearer ${await token(page)}` };
    const before = await page.request.get("/billing/provider-rules", { headers: auth });
    expect(before.ok()).toBe(true);
    const saved = await before.json();

    try {
      const status = section.getByRole("table").first();
      // a row's name starts with the provider's display name and its code (methods may name other providers)
      const row = (display: string, code: string) => status.getByRole("row", { name: new RegExp(`^${display} ${code}\\b`) });
      await expect(row("Test payments", "fake")).toContainText("configured · test payments");
      await expect(row("Test payments", "fake")).toContainText("default");
      for (const [display, code] of [["Paddle", "paddle"], ["PayPal", "paypal"], ["Cardcom", "cardcom"], ["Tranzila", "tranzila"]]) {
        await expect(row(display, code)).toContainText("not configured");
      }

      const rules = section.getByRole("table").nth(1);
      // the seeded rules: Israel through the Israeli processors and PayPal, everyone else through Paddle
      const israel = rules.getByRole("row").filter({ hasText: "1. Cardcom" });
      await expect(israel).toContainText("2. Tranzila");
      await expect(israel).toContainText("3. PayPal");
      await expect(israel.getByRole("combobox").first()).toHaveValue("IL");
      const everyone = () => section.getByRole("table").nth(1).getByRole("row").filter({ hasText: "Everyone else" });
      await expect(everyone()).toContainText("1. Paddle");
      await expect(section.getByRole("button", { name: "Save" })).toBeDisabled();

      // add the test provider as everyone else's second choice
      await everyone().getByRole("combobox", { name: "Add a provider" }).selectOption("fake");
      await expect(everyone()).toContainText("2. Test payments");
      await section.getByRole("button", { name: "Save" }).click();
      await expect(section.getByText("Payment provider rules saved.")).toBeVisible();

      await page.reload();
      await expect(everyone()).toContainText("1. Paddle");
      await expect(everyone()).toContainText("2. Test payments");

      // and take it out again through the screen
      await everyone().getByRole("button", { name: "Remove" }).nth(1).click();
      await expect(everyone()).not.toContainText("2. Test payments");
      await section.getByRole("button", { name: "Save" }).click();
      await expect(section.getByText("Payment provider rules saved.")).toBeVisible();
      await page.reload();
      await expect(everyone()).toContainText("1. Paddle");
      await expect(everyone()).not.toContainText("2. Test payments");
    } finally {
      const res = await page.request.put("/billing/provider-rules", { headers: auth, data: { rules: saved.rules, default: saved.default } });
      expect(res.ok(), await res.text()).toBe(true);
    }
  });
});

test.describe("checkout", () => {
  // A paid plan changes the account's limits, which other tests rely on: a new account of its own.
  test("asks for the billing country and completes with the test provider", async ({ page }) => {
    const email = `${unique("e2e-pay")}@example.test`;
    await signUp(page, email, "E2E Payer");
    await skipTours(page, email);

    await page.goto("/plan");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(/Plan/);
    const starter = page.locator(".plan-card").filter({ hasText: "Starter" });
    await starter.getByRole("button", { name: "Upgrade" }).click();

    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("heading", { name: /Starter/ })).toBeVisible();
    const country = dialog.getByLabel("Billing country");
    // pre-filled from the browser's language (en-US); the customer picks the country they are billed in
    await expect(country).toHaveValue("US");
    await expect(dialog).toContainText("Payment by Test payments");
    await country.selectOption("IL");
    await expect(country).toHaveValue("IL");
    await expect(dialog).toContainText("Payment by Test payments");
    await dialog.getByRole("button", { name: "Continue to payment" }).click();

    await expect(page.getByRole("heading", { name: "Test checkout" })).toBeVisible();
    await page.getByRole("button", { name: "Pay" }).click();

    await expect(page.getByText("Payment received. Your plan is active.")).toBeVisible();
    await expect(page.locator(".plan-card").filter({ hasText: "Starter" }).getByRole("button", { name: "Current plan" })).toBeVisible();

    // the billing country chosen at checkout is kept on the subscription
    const orgId = await page.evaluate(() => localStorage.getItem("lnkby.orgId"));
    const res = await page.request.get("/billing/subscription", { headers: { Authorization: `Bearer ${await token(page)}`, "X-Org-Id": orgId ?? "" } });
    expect(res.ok()).toBe(true);
    const state = await res.json();
    expect(state.subscription.billingCountry).toBe("IL");
    expect(state.provider.name).toBe("fake");
  });
});
