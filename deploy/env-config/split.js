// Split (static UI behind Caddy, see deploy/caddy/Caddyfile.split): Caddy proxies /api/* to the Go
// server and strips the prefix, so the browser stays same-origin and the server needs no CORS.
window.__ENV__ = { apiBase: "/api" };
