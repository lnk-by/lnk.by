import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// In dev we proxy /api -> the standalone Go server (:8080), which avoids any CORS setup:
// the browser talks to Vite's origin, Vite forwards to the API. In production set
// VITE_API_BASE to the real API origin and the proxy is unused.
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      // Change these targets if the Go server runs elsewhere.
      "/api": {
        target: "http://localhost:8080",
        changeOrigin: true,
        rewrite: (path) => path.replace(/^\/api/, ""),
      },
      // Baked pages + uploaded images are served by the Go server under /landingpages;
      // proxy it so preview iframes and "Open" links resolve in dev.
      "/landingpages": {
        target: "http://localhost:8080",
        changeOrigin: true,
      },
      // Landing pages behind a link's password are served by the Go server at /p (after the unlock,
      // or to their owners with a view token).
      "/p/": {
        target: "http://localhost:8080",
        changeOrigin: true,
      },
      // Social-login (OAuth) start + callback are backend routes, but the provider redirects the
      // browser back to this (Vite) origin so the final hop lands on the SPA's /auth/callback. Proxy
      // only /auth/oauth to the Go server; /auth/callback stays a frontend route. Requires
      // APP_BASE_URL=http://localhost:5173 on the server so its redirect_uri uses this origin.
      "/auth/oauth": {
        target: "http://localhost:8080",
        changeOrigin: true,
      },
    },
  },
});
