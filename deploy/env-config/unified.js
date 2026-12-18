// Unified (SERVE_UI on the Go server, see deploy/caddy/Caddyfile.unified): the API is at the server's
// root on the same origin. This MUST be set explicitly: with apiBase unset, the client falls back to
// "/api", which the Go server does not serve.
window.__ENV__ = { apiBase: "" };
