// Local dev (vite on :5173, Go server on :8080): the SPA calls /api, which vite proxies to the server.
// Same as leaving apiBase unset, since the client then falls back to VITE_API_BASE / "/api".
window.__ENV__ = { apiBase: "/api" };
