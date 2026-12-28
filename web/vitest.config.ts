import { defineConfig } from "vitest/config";

// Unit tests (npm test). Separate from vite.config.ts so the dev-server proxy stays out of tests.
export default defineConfig({
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.ts", "src/**/*.test.tsx"],
  },
});
