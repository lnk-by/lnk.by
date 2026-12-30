import { defineConfig } from "vitest/config";

// Unit tests (npm test). Separate from vite.config.ts so the dev-server proxy stays out of tests.
// Coverage (npm run test:coverage) writes to web/coverage/ (gitignored).
export default defineConfig({
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.ts", "src/**/*.test.tsx"],
    coverage: {
      provider: "v8",
      include: ["src/**"],
      exclude: ["src/**/*.test.ts", "src/**/*.test.tsx", "src/api/schema.d.ts", "src/main.tsx", "src/**/*.d.ts", "src/locales/**", "src/**/*.css"],
      // json-summary: coverage/coverage-summary.json, which CI turns into the run's summary table.
      reporter: ["text-summary", "text", "json-summary"],
      reportsDirectory: "coverage",
      // The minimums, a little under the current numbers: a change that lowers coverage fails
      // `npm run test:coverage` (and the CI web build). Raise them as coverage grows.
      thresholds: { statements: 37, branches: 87, functions: 89, lines: 37 },
    },
  },
});
