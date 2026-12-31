import { expect, test, unique, users } from "./fixtures";

test.use({ storageState: users.user.state });

// A human browser's User-Agent: bots never use a click limit up (botua.IsBot), so the visits that are
// meant to count say they are Chrome.
const human = {
  "User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36",
  Accept: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
};

test("a link with a total click limit of 2 redirects twice, then shows the limit page", async ({ page, request, shorten }) => {
  const target = `https://example.com/${unique("limited")}`;
  await page.goto("/");
  await page.getByText("Click limits").click();
  await page.getByLabel("Total limit").fill("2");
  const key = await shorten(target);
  const row = page.getByRole("row").filter({ hasText: target });
  await expect(row).toHaveCount(1);
  await expect(row.getByText("Limit reached")).toHaveCount(0);

  // Two human visits go through; the destination itself is never loaded.
  for (let i = 0; i < 2; i++) {
    const res = await request.get(`/go/${key}`, { maxRedirects: 0, headers: human });
    expect(res.status(), `visit ${i + 1}`).toBe(302);
    expect(res.headers()["location"]).toBe(target);
  }

  // The third is refused: 429 with the visitor page, no Retry-After (a lifetime total never resets).
  const refused = await request.get(`/go/${key}`, { maxRedirects: 0, headers: human });
  expect(refused.status()).toBe(429);
  expect(refused.headers()["location"]).toBeUndefined();
  expect(refused.headers()["retry-after"]).toBeUndefined();
  expect(refused.headers()["content-type"]).toContain("text/html");

  // …and a browser following the short link lands on that page, not on the destination.
  const visitor = await page.context().newPage();
  const res = await visitor.goto(`/go/${key}`);
  expect(res?.status()).toBe(429);
  await expect(visitor.getByText("This link has reached its click limit")).toBeVisible();
  expect(visitor.url()).not.toContain("example.com");
  await visitor.close();

  // The Links list marks the link as used up.
  await page.reload();
  await expect(page.getByRole("row").filter({ hasText: target }).getByText("Limit reached")).toBeVisible();
});
