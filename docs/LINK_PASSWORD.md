# Password-protected links

A short link can carry a password. Visitors see a small password page; once they enter the password they
are redirected to the target (or the link's landing page / router), and the browser remembers the unlock
for that link for 12 hours, or for as long as the link chooses (see [How long an unlock lasts](#how-long-an-unlock-lasts)).

Code: `shared/service/linkpassword` (the gate, token, limiter and pages, transport-agnostic),
`shared/service/shorturl` (storage, plan gate), `shared/httpapi` (`/go/:id` GET+POST, API) and
`aws/redirect` (the lambda). Migration `0041_link_password.sql`.

## Storage and API

- `shorturl.password_hash` — bcrypt (cost 12, the same `auth.HashPassword` as local-auth accounts); NULL =
  not protected. The password itself is never stored or returned.
- `shorturl.password_version` — bumped on every set / change / remove.
- Create / update (`POST /shorturls`, `PUT /shorturls/:id`) accept the write-only fields `password` (a
  non-empty value sets or changes it; empty or omitted keeps the current one) and `clearPassword: true`
  (removes it). Sending both is a 400. Responses carry only `hasPassword`.
- Length: 4–72 (characters at least 4, bytes at most 72 — bcrypt's input limit; longer is rejected, not
  truncated). Link passwords are shared access codes, so the account password policy doesn't apply.

## Plan gate

The entitlement switch `link_passwords` (bool, org): off on Free, on from Starter, a composable billing
feature (placeholder price $2/month). It gates *setting or changing* a password. Removing one is always
allowed, and links protected before a downgrade stay protected — we never silently unprotect a link.
Guest ("quick shorten") links can't have a password: they have no owner who could change it.

## Visit flow

The order of checks on `/go/:id` (server) and the redirect lambda is the same:

1. The link must resolve: unknown, deleted, not-yet-active or **expired** → 404 (never a form).
2. Click limits: exhausted → 429 (never a form).

   A browser gets 1 and 2 as the "link unavailable" visitor page, an API client as JSON (docs/CLICK_EVENTS.md,
   "When a link can't redirect").
3. Password gate (`linkpassword.Gate`), only for protected links:
   - a social/messenger crawler (`preview.IsCrawler`) → a neutral "Protected link" OG page (no target
     title, description or image, no redirect);
   - a valid unlock cookie → continue;
   - `GET` → the password form (200);
   - `POST` (form field `password`) → rate limit, then check: correct → set the cookie and continue with a
     **303**; wrong → the form again with an error (403); throttled → the form with an error (429 +
     `Retry-After`).
4. Count the click and redirect (302 on the server; the lambda keeps 301 for unprotected links but uses
   302 for protected ones, so a browser never caches a permanent redirect past the password). A landing
   page behind a password is served by the app at `/p`: see
   [Landing pages behind a password](#landing-pages-behind-a-password).

A link without a password answers `POST` with 405.

The form posts back to the link's own address (no `action`), so it works behind a short-domain rewrite
(`https://short/<key>` → `/go/<key>`) and keeps the query string (UTM parameters reach the stats).

**Pages.** The form is a self-contained, mobile-friendly HTML page (light/dark, show-password toggle,
`Cache-Control: no-store`, `X-Frame-Options: DENY`, `noindex`). Server-side i18n (I8 in docs/I18N.md)
isn't built yet, so the page carries its own small catalog in the web app's languages (en, ru, he, RTL for
Hebrew) chosen from `Accept-Language`; fold it into the shared catalog when I8 lands. The crawler page is
English.

## Custom password page

Instead of the built-in form, a protected link can show the org's own **Password page** — a landing page
of the `password` template (`shared/service/landingpage/layouts/password.gohtml`), made and styled in the
page editor like any other page.

- **Editable:** logo, heading, text, button label, footer, colours (background, card, text, button, button
  text) and page languages (polyglot `<key>@<lang>` values, as on every page). **Fixed:** the password
  field (with the hold-to-show eye), the submit button and the error-message slot. The editor's preview
  shows the form with a sample error so its look can be judged.
- **Choosing it:** `shorturl.password_page_id` (nullable, `REFERENCES landingpage(id) ON DELETE SET NULL`,
  added by `0041_link_password.sql`), API field `passwordPageId` on create / update / read: `null` = the
  built-in form; omitted on update = unchanged. The page must be an active `password` page of the
  link's organization (400 otherwise; a guest link can't have one). In the link editor it is the
  "Password page" select under the password ("Default" + the org's password pages, "Create one ↗" opens
  `/pages?create=password` in a new tab; the list re-reads when you come back to the tab).
- **Rendering:** the gate renders the page **per request**, not from its baked HTML:
  `shorturl.PasswordLock` loads the page with the lock (joined on: active, `password` template, same org
  as the link) and `linkpassword.Gate` renders it through `landingpage.RenderPasswordGate` with the gate's
  state — wrong password (403) or too many attempts with the retry time in minutes (429). The server and
  the lambda share this code. Everything else is as for the built-in form: the form has no `action`
  (posts back to the link's address with its query string), `Cache-Control: no-store`, the same headers,
  rate limit, cookie and 303. The gate state is bound per render (a `gate` template func, like `editing`),
  so a page's config can't fake it. The page never contains the target.
- **Fallback:** no page chosen, the page deleted (the FK nulls the column), deactivated, of another type
  or org, or failing to render → the built-in form.
- **Language:** the page language best matching the visitor's `Accept-Language` (exact tag, then the same
  primary language), else the page's default language. The page has no language bar: its baked variants
  live at other addresses, so switching there would leave the gate. Built-in texts of the layout (label,
  default button, error messages) go through the page `{{t}}` catalog (ru, he; English otherwise).
- **Crawler card:** still the neutral card (no form, no redirect, no target), but with the page's
  default-language heading as `og:title` and its logo as `og:image` (absolute, on the link's host). Both
  are chosen by the owner as the protected link's public face and say nothing about the target. The
  description stays "This link is password-protected.".
- A password page can't be a link's *landing page* (400 on attach / create) and has no "Open" / "Short
  link" actions: as a baked static page its form couldn't unlock anything. Its baked HTML still exists
  (all pages are published) but nothing links to it.

## Unlock cookie

- Name `lnk_unlock_<16 hex of sha256(key)>` (any key gives a valid name), `Path=/` (the link's public path
  differs between deployments), `HttpOnly`, `SameSite=Lax`, `Secure` when the request came over HTTPS
  (`TLS` or `X-Forwarded-Proto: https`; always on the lambda), `Max-Age` = the link's unlock duration.
- Value `v1.<password_version>.<expiry unix>.<HMAC-SHA256>` over `(key, version, expiry)`, keyed with
  `SESSION_SECRET`. Bound to the link (another link's cookie doesn't verify) and to the password version
  (changing or removing the password invalidates every outstanding cookie).
- Without `SESSION_SECRET` (e.g. `AUTH_MODE=jwt`, or the lambda without it) a random per-process secret
  is used: unlocks then don't survive a restart or move between instances — visitors are simply asked
  again. Set `SESSION_SECRET` on the redirect lambda for a stable experience.

## How long an unlock lasts

Each link chooses it in the editor's Password section ("Remember the unlock for": a number and seconds, minutes,
hours or days), stored as `shorturl.password_remember_seconds`:

| Value | Meaning |
|---|---|
| empty (`NULL`) | The platform default: `LINK_PASSWORD_REMEMBER` (`90m`, `12h`, `7d`; `0` = ask every time), or 12 hours when unset or invalid. `GET /config` reports it as `linkPasswordRememberSeconds`. |
| `0` | Ask every time: no cookie is set, so every click asks for the password. A 15-minute token is still minted for an interstitial landing page's button. |
| 1 … 31,536,000 | That many seconds, up to 365 days. |

- The API field is `passwordRememberSeconds` (omitted on update = unchanged, `null` = the default).
- A shorter choice applies at once: a cookie whose expiry is later than now + the link's current duration is
  ignored, so switching to "ask every time" locks out browsers unlocked before. A longer choice applies from
  the next unlock.
- Changing or removing the password still cancels every unlock (the password version).

## Brute force

`ratelimit` (in-memory fixed window): 10 password POSTs per 15 minutes per client IP + link, checked before
bcrypt. The client IP is gin's `ClientIP()` (honours `TRUSTED_PROXIES` / `TRUSTED_PLATFORM`) on the server
and API Gateway's `sourceIp` on the lambda. Showing the form is never throttled. bcrypt itself costs ~0.25 s
per guess. The limiter is per process: one budget on the standalone server, one per warm instance on the
lambda.

## Statistics

A click is counted only when the visitor is actually redirected (after unlocking, or with a valid cookie).
Showing the form, a wrong password, a throttled attempt and a crawler visit count nothing. Validity windows
and click limits work as before.

## Previews

Protected links never get a target preview: `preview.Capture`, `Refresh` and `CaptureLandingPage` skip
them, and `preview.Store` refuses to write one in the same statement (so a capture in flight when the
password is set can't slip it in). Setting a password drops the cached preview and thumbnail. Crawlers get
the neutral page described above.

## Landing pages (interstitials)

The interstitial's CTA looks up the entry link's onward target with `GET /shorturls/:id/target`. For a
protected link that lookup would bypass the password, so it requires `?u=<unlock token>`. After unlocking,
the redirect to the page appends `&u=<token>` next to `?s=<key>`, and the interstitial script forwards it.
Pages baked before this change don't forward `u`: their CTA stays hidden for protected links until the page
is saved (re-baked) again.

## Landing pages behind a password

A published page is normally a static file in public storage (`landingpages/pages/`, the public bucket on
AWS), so anyone who has its address can open it. A page that a password-protected link points at is kept
out of there and served by the app instead, only after the link's unlock.

- **Private storage.** Such a page's files (every language) live under `landingpages/private/`, which no
  static route serves and the public bucket policy doesn't cover (docs/AWS_S3.md). `landingpage.private`
  (migration `0047_private_pages.sql`) records where a page is stored now.
- **When a page is private:** while any active link with a password points at it, also when other links
  without a password share it (they then reach it through the app too, without a password).
- **Served at `/p/<key>/<file>`**, `<file>` = `<page id>.html` or `<page id>.<lang>.html` (so the language
  bar's relative links stay inside `/p/<key>/`). The link must resolve (an expired, deleted or blocked link
  → 404) and the page must be that link's page. For a protected link the visitor needs the unlock cookie
  (checked as the redirect checks it) or the unlock token from the address (`u`), accepted for 15 minutes
  after the unlock so a forwarded address stops working soon; otherwise → 302 to `/go/<key>` (the form).
  Responses carry `Cache-Control: private, no-store`, `Referrer-Policy: no-referrer` (the address holds a
  token) and `X-Robots-Tag: noindex`. Viewing the page counts no click: the click is counted at `/go`.
- **The redirect** sends a protected link's visitor to `/p/<key>/<id>.html?s=<key>&u=<token>`, and a link
  without a password to `/p/…` when its page is private, else to the public path as before. A router
  ending on a link whose page is private does the same.
- **Owners** open a private page from the app (Pages, the page editor's "Open", the link editor's preview):
  the API's `url` for a private page is `/p/-/<id>.html?t=<view token>`, an HMAC token (SESSION_SECRET) for
  that page, valid 12 hours. `private: true` marks such pages.
- **Moving pages.** `landingpage.SyncPlacement` moves every page whose recorded placement differs from
  what its links need (one query when nothing moves), and records the new one. It runs after every
  successful write to `/shorturls`, `/landingpages`, `/campaigns` (the active organization's pages) and to
  `/organizations`, `/admin`, `/protections`, `/customers` (all pages), synchronously so a password set on a
  link takes its page out of public storage before the response; at server start; and at the API
  lambda's cold start. A page that fails to move is logged and retried on the next run. Saving a page
  writes it straight to the right storage.
- **Deployment:** on AWS the redirect lambda signs the unlock cookie and token and the API lambda (which
  serves `/p`) checks them, so both need the same `SESSION_SECRET`; without it a visitor who unlocked is
  sent back to the form. A short-domain proxy that forwards `/<key>` must forward `/p/` too. In dev, Vite
  proxies `/p/` to the Go server.
- **Not covered:** images stay in public storage (random names, no public listing); pages of expired,
  blocked or exhausted links without a password stay readable at their public address; the "form
  submitted" notification links the page's public path.

## API clients

Clients that follow redirects (curl `-L`, SDKs, link checkers, the API's own consumers) get the password
form page (HTML, 200) for a protected link, not the target. That is intended: the password is for people.
An API client that owns the link reads its target from `GET /shorturls/:id` instead.

## Deployment

The redirect lambda's API Gateway route becomes `ANY /go/{id}` (was `GET`) so the form can POST
(`.github/workflows/deploy-one-lambda.yml`). An existing deployment keeps its old `GET` route next to the
new one (both point at the same lambda); the workflow's *Remove* step now looks for `ANY` only.

## Not done

- The link-create form (quick shorten) has no password field; set it in the link editor afterwards (or via
  the API on create).
- Router chains: a router's branch targets are resolved server-side without their own passwords (the
  owner's own links in the same org). Protecting the entry link protects the whole route.
- The limiter isn't shared between instances (see Brute force); a shared store is the multi-instance
  follow-up, as for login.
- The form page isn't in the shared server i18n catalog yet (I8), and the crawler card is English only.
- A custom password page has no language switcher (see Custom password page → Language).
- No per-organization default for the unlock duration (only per link and platform-wide).
