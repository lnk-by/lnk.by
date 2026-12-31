# lnk.by web app (alpha)

The dashboard front-end — Vite + React + TypeScript. It talks to the Go API (the same
router the standalone server and the AWS API lambda run).

Starts as a single app; when the embeddable widget and the browser extension arrive, this
is promoted to a small monorepo and the shared pieces (`api-client`, `core`, `ui-kit`) are
extracted. See the UI architecture notes for the plan.

## Run it

Needs Node 24 (what CI uses; `make ci` warns on another version) and the Go server running on :8080 (see the repo root — `cd server && go run .`
with `AUTH_MODE=dev`).

```bash
cd web
npm install
npm run dev          # http://localhost:5173 ; /api is proxied to http://localhost:8080
```

Point the proxy elsewhere with `API_TARGET=http://host:port npm run dev`.
For a non-dev build, set `VITE_API_BASE` to the API origin and `npm run build`.

## API types

`src/api/types.ts` are hand-written to mirror `shared/httpapi/openapi.yaml`. Once deps are
installed you can generate types from the spec (the source of truth, with a drift-guard
test) and migrate to them:

```bash
npm run gen:api      # openapi-typescript -> src/api/schema.d.ts
```

## What's wired (this slice)

- **Auth** — dev login (`POST /dev/login`); token + active org kept in `localStorage`
  (`src/lib/session.ts`). Cognito / OIDC sign-in comes later.
- **Links** — the default view: create-on-top, list, per-row click totals (from the stats
  endpoint). Guests shorten anonymously and their links are kept in the browser
  (`src/lib/anonStore.ts`) with click data withheld as the sign-up hook.
- **Analytics / Pages** — stubs for the next slices.

## Layout

```
src/
  api/        client.ts (typed fetch wrapper), types.ts
  lib/        session.ts, useSession.ts, anonStore.ts
  components/ AppShell.tsx (topbar + sidebar)
  routes/     Login, Links, Analytics, Pages
  index.css   design tokens (ported from the approved mock) + component styles
```
