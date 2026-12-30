# API tokens

A member creates a token on the **API tokens** page (`/api-tokens`), or with `POST /apitokens`. Scripts and
integrations send it as `Authorization: Bearer lnk_…`, the same header a signed-in session uses.

## What a token can do

- **One organization.** The token's organization is always the active one: `X-Org-Id` may be left out, and
  naming another organization gets `403`.
- **A member's rights.** A token acts as the member who created it, but never with more than a member's
  rights. An admin's token can't change other members' links, and a superadmin's token has no superadmin rights.
- **Content endpoints only.** A token can call links, QR codes, campaigns, landing pages, routers, images,
  link previews, stats, conversion tracking (`/track/*`, docs/CONVERSIONS.md), `/config`, `/me` and the API docs (`apiTokenRoutes` in `shared/httpapi/apitokens.go`).
  Everything else (account, members, organizations, plans, moderation, token management, `/auth/*`) answers `403`.
- **It works in every `AUTH_MODE`.** A bearer value starting with `lnk_` is looked up as an API token, so
  `local`, `dev` and Cognito (`jwt`) deployments all accept tokens.

## Storage

- `api_token` holds a SHA-256 hash of each token, never the token itself. Tokens are `lnk_` plus 40 random
  base-62 characters (about 238 bits), so a fast hash is enough. The token is shown once, when it is created.
  Lists show only its first characters (`prefix`, e.g. `lnk_a1B2c3`).
- The row references the membership (`ON DELETE CASCADE`). Leaving the organization, or deleting the
  organization or the account, deletes the member's tokens.
- `last_used_at` is updated at most once a minute per token.
- Expiry is chosen at creation from the plan's lifetimes, the `api_token_ttls` entitlement: a comma-separated
  list of `<n>h` (hours, up to 87600), `<n>d` (days, up to 3650) or `never`; the first is the default. Paid
  plans: `30d,90d,365d,never`; elsewhere `30d,90d,365d`; a trial org can be overridden to e.g. `24h,72h`.
  API: `expiresIn` (e.g. `"90d"`), and `GET /apitokens` returns the offered `lifetimes`. A lifetime not in
  the list is refused (403); a superadmin may give any valid one. Changing the list later does not touch
  existing tokens. A member override can only narrow the organization's list.

## Plans

`max_api_tokens` limits how many tokens an organization has, counting all members (migration 0034):

| Plan | Tokens |
|---|---|
| Free | 0 (no API access) |
| Starter | 2 |
| Pro | 10 |
| Enterprise | unlimited (-1) |

These are placeholders, editable in the plan catalog and per organization or member.

- Creating a token over the limit answers `403`.
- If an organization's plan drops to 0, its existing tokens stop working (`403`) until the plan allows API
  access again.
- If the plan drops to a lower non-zero number, existing tokens keep working; new ones can't be created
  until the organization is under the limit.

## Managing tokens

Only from a signed-in session, never with a token.

- `GET /apitokens`: an admin sees every member's tokens; a member sees their own. The response also gives
  the organization's count and its plan limit.
- `POST /apitokens`: creates a token for the caller.
- `DELETE /apitokens/:id`: revokes a token. A member can revoke their own; an admin can revoke any token of
  the organization.

## Not done yet

- **Rate limits per plan.** Competitors separate tiers by requests per minute or per month (Bitly, Dub,
  Uniqode), not by number of keys.
- **Scopes,** for example read-only tokens.
- **Admin-level tokens,** for automating member management.
