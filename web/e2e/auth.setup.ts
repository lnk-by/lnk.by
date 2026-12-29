import { expect, test as setup } from "@playwright/test";
import { PASSWORD, skipTours, users } from "./fixtures";

// Makes sure each test account exists (a fresh database on every `make e2e`; a reused server on a
// local re-run already has them), then signs in through the UI and saves the session for the tests.
for (const u of Object.values(users)) {
  setup(`sign in ${u.email}`, async ({ page, request }) => {
    const res = await request.post("/auth/signup", { data: { email: u.email, name: u.name, password: PASSWORD } });
    expect([200, 409], await res.text()).toContain(res.status());

    await page.goto("/login");
    await page.locator("#email").fill(u.email);
    await page.locator("#password").fill(PASSWORD);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(page.getByRole("heading", { name: "Links", level: 1 })).toBeVisible();
    await skipTours(page, u.email);
    await page.context().storageState({ path: u.state });
  });
}
