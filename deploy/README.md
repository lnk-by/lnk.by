# Deployment examples

One web build (`web/dist`) runs in every layout. Only `env-config.js` changes: the server loads it
before the app bundle, and it holds `window.__ENV__.apiBase`.

| Layout | Who serves the UI | `env-config.js` | Caddy | Server env |
|---|---|---|---|---|
| Local dev | vite `:5173` (proxies `/api`, `/auth/oauth`, `/landingpages`) | `env-config/dev.js` (or the default in `web/public`) | — | `APP_BASE_URL=http://localhost:5173` |
| Unified | Go server (`SERVE_UI`) | `env-config/unified.js` | `caddy/Caddyfile.unified` | `SERVE_UI=<dist>`, `APP_BASE_URL=<public origin>` |
| Split | Caddy (static + proxy) | `env-config/split.js` | `caddy/Caddyfile.split` | `SERVE_UI` unset, `APP_BASE_URL=<UI origin>` |

Try unified locally without Caddy:

```sh
cd web && npm run build && cp ../deploy/env-config/unified.js dist/env-config.js
cd ../server && SERVE_UI=../web/dist APP_BASE_URL=http://localhost:8080 go run .
# open http://localhost:8080 (and register http://localhost:8080/auth/oauth/<p>/callback for social login)
```

Notes:
- **Unified needs `apiBase: ""` set explicitly.** The default `env-config.js` leaves it unset, and the
  client then falls back to `/api`, which only the vite proxy and the split Caddy serve.
- **`env-config.js` must not be cached long** (the split Caddyfile sends `no-cache`). Hashed files
  under `/assets` are immutable.
- **Behind Caddy, set `TRUSTED_PROXIES`** to Caddy's address. Otherwise click stats record Caddy's IP,
  and the geo lookup uses it too.
- **Cross-origin split is not supported yet** (UI on `app.…`, API on `api.…` with an absolute
  `apiBase`). It needs CORS on the server and a way to route the OAuth callback. Use the same-origin
  split proxy instead.
- **`/v1` is deferred to the packaging pass.** It moves every route under `/v1`, including the OAuth
  redirect URIs. See `docs/SETUP.md`.
