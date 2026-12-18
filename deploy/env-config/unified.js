// Unified (SERVE_UI on the Go server, see deploy/caddy/Caddyfile.unified): the API is at the server's
// root on the same origin. For reference only: in unified mode the server generates exactly this
// (server/main.go, unifiedEnvConfig) and ignores dist/env-config.js.
window.__ENV__ = { apiBase: "" };
