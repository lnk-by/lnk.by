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
      reporter: ["text-summary", "text"],
      reportsDirectory: "coverage",
    },
  },
});
