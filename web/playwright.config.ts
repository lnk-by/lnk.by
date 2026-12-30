import { defineConfig, devices } from "@playwright/test";

// Browser (end-to-end) tests: real Chromium, headless, against the real server and a throwaway
// Postgres (shared/test/e2eserver). Run them with `make e2e` from the repo root, which builds the
// web app, the server and the launcher first. See e2e/README.md.
const port = Number(process.env.E2E_PORT || 8089);
export const baseURL = `http://localhost:${port}`;

export default defineConfig({
  testDir: "e2e",
  outputDir: "test-results",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  workers: process.env.CI ? 2 : undefined,
  timeout: 30_000,
  expect: { timeout: 10_000 },
  reporter: process.env.CI ? [["github"], ["html", { open: "never" }]] : [["list"], ["html", { open: "never" }]],
  use: {
    baseURL,
    locale: "en-US",
    timezoneId: "UTC",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    // Signs the test users up once and saves their sessions (e2e/.auth); the other tests start signed in.
    { name: "setup", testMatch: /.*\.setup\.ts/ },
    { name: "chromium", use: { ...devices["Desktop Chrome"] }, dependencies: ["setup"] },
  ],
  webServer: {
    // From the repo root: the launcher starts Postgres + bin/server serving web/dist.
    command: `./bin/e2eserver -port ${port}`,
    cwd: "..",
    url: `${baseURL}/config`,
    reuseExistingServer: !process.env.CI,
    timeout: 120_000,
    stdout: "ignore",
    // The server's log is noise on a green run; E2E_SERVER_LOG=1 (set in CI) shows it.
    stderr: process.env.E2E_SERVER_LOG ? "pipe" : "ignore",
    // SIGTERM, not the default kill, so the launcher stops Postgres and removes its files.
    gracefulShutdown: { signal: "SIGTERM", timeout: 15_000 },
  },
});
