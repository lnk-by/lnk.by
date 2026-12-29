import { expect, test, users } from "./fixtures";

test.use({ storageState: users.user.state });

test("switching to Hebrew translates the menu and lays the page out right to left", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("html")).not.toHaveAttribute("dir", "rtl");
  await page.getByRole("combobox", { name: "Language" }).selectOption({ label: "עברית · Hebrew" });
  await expect(page.locator("html")).toHaveAttribute("dir", "rtl");
  await expect(page.getByRole("navigation").getByRole("link", { name: /Analytics/ })).toHaveCount(0);

  // The choice survives a reload; switch back so other tests see English.
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("dir", "rtl");
  await page.locator("select").first().selectOption({ index: 1 }); // English
  await expect(page.locator("html")).not.toHaveAttribute("dir", "rtl");
});
