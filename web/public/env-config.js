// Runtime config, loaded by index.html BEFORE the app bundle — so one build runs in any deployment.
// This default (empty) means "fall back to the build-time VITE_API_BASE / dev proxy". A deployment
// overwrites this file to point the SPA at its API:
//   window.__ENV__ = { apiBase: "" };                       // UI served by the API server (same origin)
//   window.__ENV__ = { apiBase: "https://api.302.ws" };     // UI on a CDN, API on its own origin
window.__ENV__ = {};
