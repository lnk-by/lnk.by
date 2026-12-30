import { expect, signUp, test, unique, users } from "./fixtures";

test.use({ storageState: users.user.state });

test("shortens a URL, lists it and redirects through it", async ({ page, request, shorten }) => {
  const target = `https://example.com/${unique("links")}`;
  await page.goto("/");
  const key = await shorten(target);
  const row = page.getByRole("row").filter({ hasText: target });
  await expect(row).toHaveCount(1);
  expect(key).toMatch(/^[\w-]+$/);

  // The short link answers with a redirect to the target.
  const res = await request.get(`/go/${key}`, { maxRedirects: 0 });
  expect([301, 302, 307, 308]).toContain(res.status());
  expect(res.headers()["location"]).toBe(target);

  // Still listed after a reload, with a real creation date.
  await page.reload();
  const reloaded = page.getByRole("row").filter({ hasText: target });
  await expect(reloaded).toHaveCount(1);
  await expect(reloaded).not.toContainText("1/1/1");
});

// KNOWN BUG: POST /shorturls answers createdAt "0001-01-01T00:00:00Z" (the column's DB default is
// not read back), so the row added from that answer shows the date as 1/1/1 until a reload.
// test.fail: this passes while the bug is there; once it's fixed Playwright reports it, and then
// the test.fail line goes.
test("a new link shows its creation date at once", async ({ page, shorten }) => {
  test.fail();
  const target = `https://example.com/${unique("created")}`;
  await page.goto("/");
  await shorten(target);
  const row = page.getByRole("row").filter({ hasText: target });
  await expect(row).toHaveCount(1);
  await expect(row).not.toContainText("1/1/1", { timeout: 2_000 });
});

// Before fix/url-safety a malformed target counted as a flagged submission (a few auto-block the
// account), so this runs on an account of its own; the message changed with that fix too.
test.describe("a fresh account", () => {
  test.use({ storageState: { cookies: [], origins: [] } });

  test("a malformed URL is refused and nothing is created", async ({ page }) => {
    await signUp(page, `${unique("typo")}@example.test`, "Typo");
    await page.getByRole("button", { name: "Skip tour" }).click();
    const input = page.getByRole("textbox", { name: "URL to shorten" });
    await input.fill("not a url");
    await page.getByRole("button", { name: "Shorten" }).click();
    await expect(page.locator(".err")).toContainText(/not a valid URL|full web address/);
    await expect(input).toHaveValue("not a url"); // kept for correcting; a success clears it
    await expect(page.getByText("No links yet")).toBeVisible();
  });
});

test("finds a link with the search box", async ({ page, shorten }) => {
  const target = `https://example.org/${unique("search")}`;
  await page.goto("/");
  await shorten(target);
  await expect(page.getByRole("row").filter({ hasText: target })).toHaveCount(1);

  await page.getByRole("searchbox").fill(target.slice(-12));
  await expect(page.getByRole("row").filter({ hasText: "example" })).toHaveCount(1);
  await page.getByRole("searchbox").fill("no-such-link-anywhere");
  await expect(page.getByRole("row").filter({ hasText: target })).toHaveCount(0);
});

test("deletes a link", async ({ page, shorten }) => {
  const target = `https://example.net/${unique("delete")}`;
  await page.goto("/");
  await shorten(target);
  const row = page.getByRole("row").filter({ hasText: target });
  await expect(row).toHaveCount(1);

  await row.getByRole("checkbox").check();
  await page.getByRole("button", { name: "Delete links" }).click();
  const confirm = page.getByRole("alertdialog", { name: "Delete 1 link?" });
  await confirm.getByRole("button", { name: "Cancel" }).click();
  await expect(row).toHaveCount(1); // Cancel keeps it

  await page.getByRole("button", { name: "Delete links" }).click();
  await confirm.getByRole("button", { name: "Delete" }).click();
  await expect(row).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole("heading", { name: "Links", level: 1 })).toBeVisible();
  await expect(page.getByRole("row").filter({ hasText: target })).toHaveCount(0);
});
