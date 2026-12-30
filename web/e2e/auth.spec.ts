import { expect, PASSWORD, signUp, test, unique, users } from "./fixtures";

test.describe("signed out", () => {
  test.use({ storageState: { cookies: [], origins: [] } });

  test("an app page asks a signed-out visitor to sign in", async ({ page }) => {
    await page.goto("/analytics");
    await expect(page.getByRole("heading", { name: "Sign in to continue" })).toBeVisible();
    await page.getByRole("main").getByRole("button", { name: "Sign in" }).click();
    await expect(page).toHaveURL(/\/login/);
  });

  test("signs in with a password and out again", async ({ page }) => {
    await page.goto("/login");
    await page.locator("#email").fill(users.user.email);
    await page.locator("#password").fill(PASSWORD);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Links", level: 1 })).toBeVisible();

    await page.getByRole("button", { name: "Skip tour" }).click({ timeout: 3_000 }).catch(() => {});
    await page.getByRole("banner").getByRole("button").last().click(); // the avatar menu
    await page.getByRole("menuitem", { name: /Sign out/ }).click();
    await expect(page.getByRole("banner").getByRole("button", { name: "Sign in" })).toBeVisible();
    await page.goto("/analytics");
    await expect(page.getByRole("heading", { name: "Sign in to continue" })).toBeVisible();
  });

  test("a wrong password is refused", async ({ page }) => {
    await page.goto("/login");
    await page.locator("#email").fill(users.user.email);
    await page.locator("#password").fill("not-the-password-1A");
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page.getByText(/invalid email or password/i)).toBeVisible();
    await expect(page).toHaveURL(/\/login/);
  });

  test("a new account starts on an empty Links screen with the tour", async ({ page }) => {
    await signUp(page, `${unique("new")}@example.test`, "New Person");
    await expect(page.getByText("No links yet")).toBeVisible();
    await expect(page.getByRole("dialog", { name: "Shorten a link" })).toBeVisible();
    await page.getByRole("button", { name: "Skip tour" }).click();
    await expect(page.getByRole("dialog", { name: "Shorten a link" })).toBeHidden();
  });
});
