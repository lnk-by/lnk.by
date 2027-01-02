# Conversion tracking

Click analytics say how many people a link brought. Conversion tracking says what they did afterwards on
the customer's own site: signed up (a **lead**), paid (a **sale**), or got their money back (a **refund**).
Each of these is credited to the short-link click that brought the visitor, so Analytics can show which
links, campaigns, countries, devices and QR codes bring sign-ups and revenue.

Migration `0068_conversions.sql`. Code: `shared/service/clickid`, `shared/service/conversion`,
`shared/service/stats/conversions.go`, `shared/httpapi/conversions.go`, `shared/httpapi/lnkby.js`. UI:
Settings → Conversion tracking (`/settings/conversions`), the link editor, and Analytics.

## How it works

1. **Click id.** When a tracked link is clicked, the redirect makes a random click id, adds it to the
   destination as `lnk_cid=<id>`, and stores it on the click row (`click_event.click_id`).
   `https://lnk.by/spring` → `https://shop.example.com/pricing?utm_source=x&lnk_cid=3kTMd92xYQb`
2. **The site keeps it.** Either `lnkby.js` stores it in a first-party cookie, or the site's backend reads the
   parameter and saves it with the visitor's session or account.
3. **The site reports.** When something happens it calls the API with the click id (and/or its own customer
   id): from the backend with an API token (verified), or from the page with `lnkby.track()` (unverified).
4. **Attribution.** lnk.by finds the click, checks the organization's attribution window and model, and stores
   the conversion credited to that click's link, with the click's country, device and QR code.

### The click id

A 64-bit number, base62-encoded (at most 11 characters, `[0-9A-Za-z]`): the high 32 bits are the seconds since
2025-01-01 and the low 32 bits are random. It is made in Go before the redirect answers, so the redirect never
waits for it. The embedded time lets a lookup touch one or two monthly `click_event` partitions only
(`click_id = $1 AND org_id = $2 AND ts within ±1 h`, with a partial index on `click_id`). It is not secret and
doesn't identify a person: it only names one click.

No id is added (and none is stored) when:

- tracking is off for the link (its own setting, else the organization's default, else off);
- the click is from a bot or has no user agent;
- the target isn't a web URL (`mailto:`, `tel:`, app links) or is a pre-signed URL (S3/GCS/Azure signatures):
  an extra parameter would break it (the same rules as UTM passthrough, docs/UTM.md);
- the link opens a landing page (see Limitations) or the target already has an `lnk_cid`.

Router hops (docs/FLOWS.md) record their own clicks without an id; the entry link's click carries it.

## Setup

1. **Plan.** Conversion tracking needs a plan with `conversionsMonthly` other than 0 (see Plans and quotas).
2. **Turn it on.** Settings → Conversion tracking: set *Track new and inheriting links* to On (the default for
   every link set to "Organization default"), or turn it on per link in the link editor (*Conversion
   tracking*: Organization default / On / Off). Existing links are "Organization default" after the migration,
   so turning the default on covers them too.
3. **Attribution.** Model: last click (default) or first click. Window: 1–365 days, default 90.
4. **Report conversions** from the backend (recommended, below) and/or the page (`lnkby.js`, below).

## Server API (verified)

Authenticated with an API token of the organization (`Authorization: Bearer lnk_…`, docs/API_TOKENS.md;
tokens have no scopes, so any token of the organization may report conversions) or a signed-in member with
`X-Org-Id`. JSON bodies; unknown fields are refused (400) so a typo doesn't silently lose data. A new
conversion answers **201**, a repeat answers **200** with `"duplicate": true` (nothing is counted twice).
Amounts are integers in minor units (cents); currencies are ISO 4217 and are never converted.

```bash
# a lead: attach the customer to the click
curl -X POST https://api.lnk.by/track/lead -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \
  -d '{"clickId": "3kTMd92xYQb", "customerId": "user-123", "eventName": "signup"}'

# a sale, later, without the click id: credited through the customer
curl -X POST https://api.lnk.by/track/sale -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \
  -d '{"customerId": "user-123", "amount": 4999, "currency": "USD", "invoiceId": "INV-1001"}'

# a partial refund, then the rest
curl -X POST https://api.lnk.by/track/refund -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \
  -d '{"invoiceId": "INV-1001", "refundId": "r1", "amount": 1000}'
curl -X POST https://api.lnk.by/track/refund -H "Authorization: Bearer lnk_…" -H "Content-Type: application/json" \
  -d '{"invoiceId": "INV-1001", "refundId": "r2"}'
```

| Endpoint | Body | Idempotent on |
|---|---|---|
| `POST /track/lead` | `clickId?`, `customerId?` (one of them required), `eventName?` (default `lead`, ≤ 64), `timestamp?` | customer + event name (or click + event name without a customer) |
| `POST /track/sale` | `amount` (≥ 0), `currency`, `invoiceId` (printable ASCII, ≤ 128), `clickId?`, `customerId?`, `eventName?` (default `sale`), `timestamp?` | `invoiceId` |
| `POST /track/refund` | `invoiceId` of a recorded sale, `refundId?` (≤ 64), `amount?` (> 0; default: what is left), `timestamp?` | `invoiceId` + `refundId` (one refund per invoice without it) |

`timestamp` (RFC 3339) defaults to now; it may be at most 5 minutes ahead and 365 days back. The answer:

```json
{"id": "…", "type": "sale", "attributed": true, "key": "spring", "clickId": "3kTMd92xYQb",
 "verified": true, "timestamp": "2026-12-30T10:00:00Z"}
```

Errors (`{"error": "…"}`):

| Status | When |
|---|---|
| 400 | malformed JSON, an unknown field, a malformed click id, neither click nor customer, a negative sale amount ("use /track/refund"), a bad currency, a refund above what is left of the sale |
| 401 | no or an invalid token |
| 403 | the plan has no conversion tracking ("conversion tracking is not available on plan N"), or the monthly quota is used up ("conversion quota of N a month reached for plan P"), as other plan quotas |
| 404 | the click id isn't a click of this organization; the refund's invoice isn't a recorded sale |

**On AWS** the click row is written asynchronously by the stats lambda, so a lead reported within a second
or two of the click may get a 404 for its click id. Retry after a few seconds (or report the lead with the
customer id later).

## The browser path: lnkby.js (unverified)

For sites without a backend integration. Create a **publishable key** (Settings → Conversion tracking →
Publishable keys) with the origins of your site, then add to every page:

```html
<script src="https://api.lnk.by/lnkby.js" data-key="lnkpk_…" data-days="90" async></script>
<script>
  // after sign-up
  lnkby.track("signup", { customerId: "user-123" });
  // on the thank-you page
  lnkby.track("purchase", { customerId: "user-123", amount: 4999, currency: "USD", invoiceId: "INV-1001" });
</script>
```

- **The script** (`GET /lnkby.js`, embedded in the API binary, `Cache-Control: public, max-age=3600`) has no
  dependencies. On load it reads `?lnk_cid=` and stores it in the cookie `lnk_cid` on the site's own domain
  (`SameSite=Lax`, `Secure` on https, `Max-Age` = `data-days` days, the attribution window; a newer click
  replaces an older one). `data-api` overrides the API base (default: where the script came from);
  `data-domain` sets the cookie domain (e.g. `.example.com` to share it across subdomains).
- **`lnkby.track(eventName, {customerId, amount, currency, invoiceId, type})`** returns a Promise of
  `{ok, status, …answer}` and never throws. An event with an amount or an invoice id is a sale, anything else a
  lead (`type` overrides). Calls made before the script loaded can be queued:
  `window.lnkby = window.lnkby || []; lnkby.push(["track", "signup", {customerId: "u1"}])`.
- **The endpoint** `POST /track/browser/{key}` (and its `OPTIONS` preflight) is public and checks the key
  (unknown, revoked or expired: 401) and the `Origin` header against the key's allowed origins (else 403, and no
  CORS headers). CORS is answered for that origin only (`Access-Control-Allow-Origin: <origin>`,
  `Vary: Origin`); the rest of the API keeps its own CORS.
- **Unverified.** Anyone who can read the page can send such a request, so these conversions are stored with
  `verified: false`, counted separately in Analytics ("N of these were reported by browsers"), and refunds are
  not accepted from browsers. An unknown or stale click id is not an error here: the conversion is stored
  unattributed.
- **Rate limits**, per API process: 60 a minute per key and client IP, 1,200 a minute per key (429 with
  `Retry-After`).
- **Keys** (`lnkpk_` + 24 random characters, at most 10 active per organization, 20 origins each) can be edited
  (name, origins), **rotated** (a new key with the same origins; the old one keeps working for 24 hours) and
  **revoked** (stops at once). A rotated key in its grace period doesn't count toward the 10, so a key can be
  rotated at the limit; only an active key can be rotated, and at most 10 rotated keys can be in their grace
  period at once.

## Attribution

Per organization (Settings → Conversion tracking): the **model**, last click (default) or first click, and
the **window**, 1–365 days (default 90; a conversion counts for a click at most this old).

- **A click id given** (lead or sale): the click is credited when it lies in the window. With a customer id,
  the click is also attached to the customer.
- **A customer id given**, without a click id or with one outside the window: the customer's attached clicks
  are used. lnk.by keeps the customer's first and last click (`conversion_customer`); the model picks one, and if
  that one is outside the window the other is tried.
- **A lead attaches** the customer to a click. A later sale for that customer is credited even without a click
  id. A sale with a click id and no earlier lead works too (and attaches the customer if given).
- **Nothing to credit**: the conversion is still stored and counted (and shown as "Not from a link").
- **Refunds** are credited to their sale's click and stored as negative amounts, so net revenue per link is
  sales + refunds.
- Clicks of bots never get an id, so they can't be credited.
- The credited click's country, device and QR code are copied onto the conversion, so breakdowns keep working
  after click retention drops the click row. A deleted link's conversions stay (link becomes empty), revenue
  included.

## Data model

| Table | What |
|---|---|
| `click_event.click_id BIGINT` | the click id (nullable; partial index) |
| `organization.conversion_tracking / conversion_model / conversion_window_days` | the default for links, last/first, 1–365 |
| `shorturl.conversion_tracking BOOLEAN` | per link: NULL = inherit, true/false |
| `conversion_event` | one row per lead, sale or refund: org, type, event name, time, credited link/click (time, country, device, QR), hashed customer, amount, currency, invoice, `refund_of`, `dedupe_key`, source (server/browser), verified |
| `conversion_customer` | per org and hashed customer: first and last attributed click, lead time |
| `conversion_usage` | conversions per org and month (the quota) |
| `conversion_key` | publishable keys: key, allowed origins, created/last used/expires/revoked |
| `entitlement.conversions_monthly` | the plan's monthly allowance |

**Why `conversion_event` isn't partitioned:** idempotency needs a unique `(org_id, dedupe_key)` across all
time, and a partitioned table can only have unique keys that include the partition key. Conversions are also
orders of magnitude fewer than clicks. If it ever grows large, partition by month and move the dedupe check to
a small side table of keys.

**Customer ids** are never stored as given: lnk.by stores `sha256(org id ‖ 0x00 ‖ customerId)`. That is
pseudonymization, not anonymization (whoever knows the id can recompute the hash), but it keeps raw emails or
account numbers out of the database and makes hashes from different organizations unrelated. Exports never
contain the customer.

**Dedupe keys:** `sale:<invoice>`, `refund:<invoice>:<refundId|full>`, `lead:<event>:<customer hash>` or
`lead:<event>:c<click id>`.

## Redirect cost

The effective setting (link, else organization default) comes with the redirect's existing lookup
(`RetrieveValidSQL`, a subquery on `organization` in the same statement), and the click id travels in the
existing stats write. So the redirect makes **no extra database round trip**, for tracked and untracked links
alike, and conversion logic can't fail a redirect (it is pure string work on the target). On AWS the id goes
to the stats-record lambda inside the stats event, which stores it on the click row.

## Analytics

Analytics (organization, a selection of links, or one link) has a **Conversions** section
(`GET /stats/conversions`, same scope parameters as `/stats/summary`): clicks (humans) → leads → sales with
rates, net revenue per currency (and a sales/refunds/net table when there are several), the unverified count,
and breakdowns by link, campaign, country, device and QR code (at most 100 values each). **Export CSV**
(`GET /stats/conversions/export`) has one row per conversion: time, type, event, link, campaign, amount,
currency, invoice, source, verified, country, device, QR, click time. Conversions are counted on the day they
happened, in the viewer's time zone.

## Plans and quotas

`conversionsMonthly` (entitlement `conversions_monthly`): conversions (leads, sales and refunds) recorded per
calendar month, UTC; 0 = conversion tracking not available, -1 = unlimited. Duplicates don't count. Over the
quota, `/track/*` answers 403 like other plan quotas, and the usage meter (Plan screen, docs/USAGE.md) shows
`conversionsMonthly`.

**Placeholder numbers (to be decided by the business):**

| Plan | conversionsMonthly |
|---|---|
| Free (0) | 0 |
| Starter (1) | 1,000 |
| Pro (2) | 25,000 |
| Enterprise (3) | unlimited |
| Composable options | 0 / 1,000 / 10,000 / 100,000 / unlimited priced 0 / 3 / 9 / 29 / 49 USD (feature_price) |

Without the plan, turning tracking on (organization default or a link set to On), creating keys, and
reading the report answer 403. The redirect doesn't check the plan; a link left on after a downgrade still gets
ids, but conversions are refused.

## Privacy (EU)

The click id in the URL and the `lnk_cid` cookie link a visit to a click, and a customer id links it to an
account. Under the ePrivacy Directive and GDPR a cookie for analytics or attribution generally needs consent:
load `lnkby.js` only after the visitor agrees, if your consent banner requires it, or report from your backend
under your own lawful basis. lnk.by stores no IP address with a conversion and only hashed customer ids. As
with all analytics, the customer is the controller of the data they send.

## Limitations

- **Landing pages:** a link that opens a lnk.by landing page doesn't get a click id yet (the page's button
  forwards only `utm_*`).
- **AWS timing:** a click id reported within seconds of the click may not be found yet (404; retry).
- **Rate limits** of the browser endpoint are per process; on Lambda each instance has its own.
- **One currency per sale**; no conversion between currencies.
- **Retention:** a click id is found only while its click row is kept (the plan's stats history); conversions
  themselves are kept.

## Deferred

- **Router A/B winner by conversions** (docs/FLOWS.md): pick a split's winner by downstream sales, needs the
  click id carried through router hops.
- **`conversion.*` notifications** (docs/NOTIFICATIONS.md): a webhook or chat message on a lead or a sale.
- **Payment integrations**: Stripe, Paddle and Shopify webhooks that report sales and refunds without code.
- **Affiliate / partner payouts** based on attributed revenue.
- Click ids on landing-page buttons; a shared rate-limit store; more models (linear, time decay).
