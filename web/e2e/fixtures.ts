import { test as base, expect, type Page } from "@playwright/test";

/** The accounts auth.setup.ts signs up; each test's browser starts signed in as `user`. */
export const PASSWORD = "Passw0rd-e2e!";
export const users = {
  user: { email: "e2e-user@example.test", name: "E2E User", state: "e2e/.auth/user.json" },
  // Listed in SUPERADMIN_EMAILS by shared/test/e2eserver.
  admin: { email: "e2e-admin@example.test", name: "E2E Admin", state: "e2e/.auth/admin.json" },
};

/** A value no other test (or retry) uses, for names and URLs a test looks for afterwards. */
export const unique = (prefix: string) => `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`;

/**
 * `test` fails a test whose page threw an uncaught error or logged a console error, even when every
 * assertion passed: a broken screen often still shows its heading.
 */
export const test = base.extend<{ pageErrors: string[]; shorten: (target: string) => Promise<string> }>({
  /**
   * Shortens target on the Links screen (the page must be on it) and returns the new short key. The
   * link is deleted after the test: the Free plan's 25-link cap would otherwise fill up across runs.
   */
  shorten: async ({ page }, use) => {
    const keys: string[] = [];
    await use(async (target) => {
      await page.getByRole("textbox", { name: "URL to shorten" }).fill(target);
      await page.getByRole("button", { name: "Shorten" }).click();
      const href = await page.getByRole("row").filter({ hasText: target }).getByRole("link").first().getAttribute("href");
      const key = href!.split("/go/")[1];
      keys.push(key);
      return key;
    });
    if (keys.length === 0) return;
    const auth = await page.evaluate(() => ({ token: localStorage.getItem("lnkby.token"), org: localStorage.getItem("lnkby.orgId") }));
    for (const key of keys) {
      // 404 when the test deleted it itself.
      await page.request.delete(`/shorturls/${key}`, { headers: { Authorization: `Bearer ${auth.token}`, "X-Org-Id": auth.org ?? "" } });
    }
  },
  pageErrors: [
    async ({ page }, use) => {
      const errors: string[] = [];
      page.on("pageerror", (e) => errors.push(`pageerror: ${e.message}`));
      page.on("console", (m) => {
        if (m.type() === "error" && !ignoredConsole(m.text())) errors.push(`console: ${m.text()}`);
      });
      await use(errors);
      expect(errors, "errors in the browser console").toEqual([]);
    },
    { auto: true },
  ],
});

// A failed network request is logged by the browser itself; tests that expect one (a 4xx the screen
// handles) would otherwise fail. The screen's handling is what the test checks.
function ignoredConsole(text: string) {
  return text.startsWith("Failed to load resource");
}

export { expect };

/** Signs up through the UI; with no mail server configured the account is verified at once. */
export async function signUp(page: Page, email: string, name: string) {
  await page.goto("/signup");
  await page.locator("#name").fill(name);
  await page.locator("#email").fill(email);
  await page.locator("#password").fill(PASSWORD);
  await page.locator("#confirm").fill(PASSWORD);
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(page.getByRole("heading", { name: "Links", level: 1 })).toBeVisible();
}

/** Marks the first-visit tours seen for email, so their pop-ups don't cover the screen. */
export async function skipTours(page: Page, email: string) {
  await page.evaluate((e) => {
    for (const id of ["links", "analytics", "router"]) localStorage.setItem(`lnkby.tour.${id}.${e}`, "1");
  }, email);
}
