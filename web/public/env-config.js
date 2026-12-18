// Runtime config, loaded by index.html BEFORE the app bundle — so one build runs in any deployment.
// This default (empty) means "fall back to the build-time VITE_API_BASE / dev proxy". A deployment
// overwrites this file to point the SPA at its API:
//   window.__ENV__ = { apiBase: "" };                       // UI served by the API server (same origin)
//   window.__ENV__ = { apiBase: "/api" };                   // split: Caddy proxies /api to the server
// Per-layout examples are in deploy/env-config/ (see deploy/README.md). An absolute cross-origin apiBase
// is not supported yet: the server has no CORS.
window.__ENV__ = {};
