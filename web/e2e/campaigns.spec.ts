import { expect, test, unique, users } from "./fixtures";

test.use({ storageState: users.user.state });

// The Free plan allows one campaign, so the test removes it again: create, rename, keep across a
// reload, delete.
test("creates a campaign and deletes it", async ({ page }) => {
  const name = unique("Spring sale");
  await page.goto("/campaigns");
  await page.getByRole("textbox", { name: "New campaign name" }).fill(name);
  await page.getByRole("button", { name: "Create" }).click();
  const row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toHaveCount(1);
  // The row comes from the create (and then the rename) answer, so it shows the real date at once,
  // not a zero time's 1/1/1.
  await expect(row).not.toContainText("1/1/1");

  await row.getByRole("button", { name: "Rename" }).click();
  const editing = page.getByRole("row").filter({ has: page.getByRole("button", { name: "Save" }) });
  await editing.getByRole("textbox").fill(`${name} renamed`);
  await editing.getByRole("button", { name: "Save" }).click();
  await expect(row).toContainText(`${name} renamed`);
  await expect(row).not.toContainText("1/1/1");

  await page.reload();
  await expect(row).toHaveCount(1);
  await expect(row).not.toContainText("1/1/1");

  await row.getByRole("button", { name: "Delete" }).click();
  const confirm = page.getByRole("alertdialog");
  if (await confirm.isVisible().catch(() => false)) await confirm.getByRole("button", { name: /Delete/ }).click();
  await expect(row).toHaveCount(0);
  await expect(page.getByText("No campaigns yet")).toBeVisible();
});
