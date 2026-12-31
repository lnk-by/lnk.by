# Notifications

Webhooks and chat messages (Slack, Microsoft Teams, Telegram, Discord) when something happens in an
organization: a form is submitted, a link is created, changed, deleted, reaches its click limit or is
clicked. Organization admins set them up in **Settings → Notifications** (`/settings/notifications`)
or through the API (`/notifications/...`, documented in `shared/httpapi/openapi.yaml`).

The same machinery delivers a form page's answers to the page's own **Submit URL** (the "form relay"),
with retries; see [Form submissions](#form-submissions). It also feeds the **in-app inbox**: every
`system.alert` (rule-based alerts about problems and limits) is delivered to the organization's inbox
without any subscription, and to the subscriptions that chose it; see [INBOX.md](INBOX.md).

## Architecture: a module that can become a service

Notifications are a **modular monolith** component: today they run inside the server, but they are
built so that they can be moved into their own process, or their own service, without changing the
code that produces events.

```
 producers (httpapi, stats, …)                       shared/service/notify
 ───────────────────────────                         ─────────────────────────────────────────────
 notify.Publish(ctx, event)          ──INSERT──▶     notify.outbox      (one row per event)
 notify.PublishTx(ctx, tx, event)    (same tx)            │ worker: claim (SKIP LOCKED), CEL filter
 notify.PublishStmt(event) → batch                        ▼
                                                     notify.delivery    (one row per subscription × event)
                                                          │ worker: jq transform, signed HTTP, retries
                                                          ▼
                                                     Slack / Teams / Telegram / Discord / your webhook
                                                     (+ system.alert → notify.inbox_item: the built-in inbox delivery)
```

* **One API for producers.** Other code only calls `notify.Publish`, `notify.PublishTx` (inside the
  producer's transaction: the transactional-outbox pattern, so an event exists iff the change was
  committed), `notify.PublishStmt` (a statement to add to an existing `db.BulkExec` batch) or
  `notify.PublishAsync`. Management (subscriptions, logs) is `notify.CreateSubscription` & co, called only
  by the `/notifications` routes.
* **A self-contained, versioned envelope.** Each event carries a full snapshot of what it is about
  (the link, the page and the answers, the clicks). The worker never reads another domain's tables, so
  it can run anywhere that can reach the `notify` schema.
* **Its own schema.** `notify.subscription`, `notify.outbox`, `notify.delivery` (migration
  `0043_notifications.sql`), and the inbox: `notify.alert`, `notify.inbox_item`, `notify.inbox_read`,
  `notify.inbox_mute` (migration `0063_inbox_alerts.sql`, docs/INBOX.md). No foreign keys to other domains (`org_id` is a plain UUID); organization
  deletion calls `notify.DeleteOrg`.
* **Boundary rules, enforced by a test** (`shared/service/notify/boundary_test.go`): no Go file outside
  `shared/service/notify` may name a `notify.<table>` in SQL, or import `notify/internal/...`.
* **Inside:** `internal/store` (all SQL), `internal/filter` (CEL), `internal/transform` (jq and the
  presets), `internal/send` (requests, signing, SSRF-safe client), `internal/worker` (dispatch,
  batching, delivery, retries), `internal/samples` (sample events).

### Where the worker runs

| Deployment | How |
|---|---|
| Standalone server (default) | `NOTIFY_WORKER=inproc` (default): a goroutine in the server; it stops gracefully on SIGINT/SIGTERM after the HTTP server. |
| Separate process | `NOTIFY_WORKER=off` on the servers, and run `server/cmd/notifier` (`cd server && go run ./cmd/notifier`, same `.env`). Any number of notifiers and in-process workers can run together: rows are claimed with `FOR UPDATE SKIP LOCKED`, so each delivery is sent by one worker. |
| AWS | Lambda `aws/notify/drain`, invoked every minute by an EventBridge rule; it drains until nothing is due, keeping a reserve before its timeout (60s). Deploy it with the **Notification drain lambda** checkbox of *Manage Application* (`deploy-matrix.yml`): it gets no API route, a 60-second timeout and the `rate(1 minute)` rule `aws_notify_drain_schedule` (removed with the lambda). |

**AWS networking:** the drain lambda, like the other lambdas, is put in the default VPC. A lambda in a VPC
has no internet access unless the VPC routes through a **NAT gateway**; without one, every delivery times
out. Either add a NAT gateway (and private subnets for the lambda), or deploy the drain lambda without
a VPC config if the database is reachable from outside the VPC. The API lambda's **Send test** makes the
same outbound call, so it needs the same route.

**Extracting it into a service** later: move `shared/service/notify` into its own module/binary, point
it at its own database (the schema has no foreign keys out), and replace the outbox insert behind
`Publish`/`PublishTx` with whatever transport is chosen (still written in the producer's transaction,
then relayed). Producers don't change.

### Configuration

| Variable | Default | |
|---|---|---|
| `NOTIFY_WORKER` | `inproc` | `inproc` or `off` |
| `NOTIFY_POLL_INTERVAL` | `2s` | idle wait between rounds |
| `NOTIFY_CLICK_BATCH_WINDOW` | `1m` | how long clicks wait to be batched |
| `NOTIFY_CONCURRENCY` | `4` | parallel sends per worker |
| `NOTIFY_ALLOW_PRIVATE_TARGETS` | `false` | **development only**: allow localhost/private targets (a local receiver) |

## The envelope

Every event, and the body a generic webhook receives:

```json
{
  "id": "6f1c2a9e-4b7d-4c1e-9a3f-1e2d3c4b5a60",
  "type": "form.submitted",
  "specVersion": "1.0",
  "time": "2026-12-20T14:03:05.12Z",
  "orgId": "0193d6a4-1b2c-7d3e-8f40-5a6b7c8d9e0f",
  "source": "/landingpages/2b7e1c4d-5a6f-4e3d-8c9b-0a1b2c3d4e5f",
  "data": { "...": "depends on type" }
}
```

* `id` is unique per event: receivers should de-duplicate on it (a retried delivery repeats it).
* `specVersion` changes only on an incompatible change; new fields may be added at any time.
* Event order is not guaranteed.

### Event types

| Type | When | `data` |
|---|---|---|
| `form.submitted` | a visitor submits a form page | `{page: {id, name, url}, submission: {id, submittedAt, fields}}`; a field is a string, or a list for a repeated field (checkboxes) |
| `link.created` | a short link is created | `{link, actor}` |
| `link.updated` | a short link is changed | `{link, previous, actor}` (`previous`: the link before) |
| `link.deleted` | a short link is deleted | `{link, actor}` |
| `link.limit_reached` | a click uses up a link's total, daily or hourly limit | `{link, period: "total"\|"day"\|"hour", bucket}`; once per period (`bucket` is the day or hour) |
| `link.clicked` | clicks, batched | `{count, clicks: [click…]}` |
| `link.down` | a monitored link's target is confirmed down (docs/LINK_HEALTH.md) | `{link, host, status: "down", cause: "unreachable"\|"failing"\|"gone", httpStatus?, backup?, unavailable?}` (`backup`: where visitors go now; `unavailable`: they see the "temporarily unavailable" page) |
| `link.recovered` | a broken monitored link works again | `{link, host, status: "up"}` |
| `system.alert` | a rule raised an alert (a problem, a limit nearly or fully used, billing; docs/INBOX.md) — once per alert, not on every check | `{alertId, key, subject?, severity: "info"\|"warning"\|"problem", audience: "admins"\|"members"\|"user"\|"user_admins", userId?, title, body?, link?, url?, params?}` |
| `request.created`, `request.commented`, `request.decided` | a request needs a decision, got a comment, or was approved / rejected / withdrawn (docs/REQUESTS.md); their inbox items are written by the requests module directly, these events only reach subscriptions | `{request: {id, type, status, title, link, url?}, actor, comment?}` (a superadmin actor is shown as "lnk.by") |
| `org.activity` | a team, access or plan change of the organization, from its audit log (docs/AUDIT.md, "Notifications") | `{action, result, actorKind, actor?, object?: {type, id, label}, changes?}`; `changes` as the audit log records them (secrets: only `note: "redacted"`); no client IP |
| `notification.test` | **Send test** | `{message, subscription: {id, name}}` |

`link`: `{key, shortUrl, target, campaignId?, campaignName?, landingPageId?, routerId?, validFrom?,
validUntil?, totalLimit?, dailyLimit?, hourlyLimit?}`. `actor`: `{id, email, name?}` (absent for API
calls without a user).

`click`: `{key, shortUrl, target, time, country?, device?, os?, browser?, referrer?, qr?, ref?,
utmSource?, utmMedium?, utmCampaign?, utmTerm?, utmContent?}`. `qr` is present for a QR scan (`""` for the
link's default QR code), `country` is an ISO code.

Examples of every type are in `shared/service/notify/internal/samples/samples.go`, and
`GET /notifications/event-types` returns them.

### Clicks

`link.clicked` is opt-in (subscribe to it explicitly) and built so it can't slow down redirects:

* The click is written in the **same database round trip** as the click counters (`notify.PublishStmt`
  in the stats batch), and only when the organization has an enabled `link.clicked` subscription. No
  HTTP happens on the redirect (tested: `TestRedirectDoesNotWaitForNotifications`).
* Bots (by user agent) are not clicks.
* The worker waits `NOTIFY_CLICK_BATCH_WINDOW` (1 minute) after the oldest click, then sends **one
  delivery per subscription with up to 100 clicks**; more clicks make more deliveries.
* A subscription's filter is applied to **each click** (as a single-click event: `data` is one click),
  so `data.country == "DE"` keeps only German clicks.

### System alerts and the inbox

`system.alert` is the one event type written to the outbox even when no subscription listens: the worker
always delivers it to the **inbox** of its organization (`notify.inbox_item`, read state per user), the
built-in delivery that needs no setup. Subscriptions that choose `system.alert` get it too, through their
filter and preset as usual: `data.severity == "problem"`, `data.key.startsWith("billing.")`,
`data.key in ["usage.full", "router.dead_target"]`. `link` is the in-app route to the fix; `url` is the same
made absolute with `APP_BASE_URL` (first entry) when that is set — the chat presets link to it.

The alerts themselves (rules, dedup per organization × key × subject, auto-resolve, 24-hour cool-down) are
described in [INBOX.md](INBOX.md). The inbox keeps items 90 days (purged in the worker's hourly pass, with
the delivery log).

## Subscriptions

A subscription has a name, on/off, one or more event types, an optional **filter**, a **destination**
(preset + target) and an optional custom **transform**.

### Filters (CEL)

A [CEL](https://cel.dev) expression that must be true for the event to be sent. Variables: `event` (the
envelope) and `data` (its `data`). Empty = every event. It is checked on save; at most 4,000 characters
and a cost limit, evaluated with a 1-second timeout.

```
data.page.name == "Contact us"
has(data.link.campaignName) && data.link.campaignName.startsWith("spring")
data.submission.fields.email.endsWith("@example.com")
event.type == "link.deleted" || data.link.key in ["promo", "sale"]
has(data.qr) && data.country in ["DE", "AT", "CH"]            // link.clicked: per click
```

An absent field is an error, not false: guard optional fields with `has(...)`. A filter that errors at
delivery time makes a failed delivery with the error in the log. The wizard's *Simple* mode writes such
guarded conditions for you.

### Transforms (jq)

The request body is produced by a [jq](https://jqlang.org) program (run with
[gojq](https://github.com/itchyny/gojq)) whose input is the envelope. Each preset has a template; choose
**Customize** to start from it. Available:

* `$target` (`{chatId, method}`) and `$subscription` (`{id, name}`).
* Helpers (`GET /notifications/presets` returns them as `prelude`):
  `lnk_message` (the event as `{icon, title, text, url, fields: [{name, value}]}` in English),
  `lnk_click` (one click as a line), `lnk_text` (any value as text), `lnk_trunc(n)`, `lnk_slack`
  (Slack escaping), `lnk_period`.
* No I/O: `env`/`$ENV` are empty, `input`/`inputs` and modules are unavailable.
* Limits: 20,000 characters of source, 2 seconds, 256 KiB of output; the first output is used.

The live preview (`POST /notifications/preview`) runs the filter and the transform on a sample (or on a
given event) on the server, and shows the request that would be sent with its secrets masked.

### Presets

| Preset | Target | Body |
|---|---|---|
| `slack` | Incoming webhook URL (`https://hooks.slack.com/services/…`) | Block Kit: a section with the title, fields, a context link; `text` fallback. mrkdwn is escaped. |
| `teams` | A **Workflows** webhook URL: in the channel, *Workflows → "Post to a channel when a webhook request is received"*. (Office 365 connectors / "Incoming Webhook" are retired by Microsoft.) | `{type: "message", attachments: [{contentType: "application/vnd.microsoft.card.adaptive", content: <Adaptive Card 1.4: title, FactSet, Open button>}]}` |
| `telegram` | Bot token (from @BotFather) and chat ID (`-100…` or `@channel`); the bot must be in the chat | `sendMessage` with `parse_mode: HTML` (text escaped), cut to Telegram's limit at a line boundary |
| `discord` | Channel webhook URL | an embed (title, fields, URL); `allowed_mentions: {parse: []}` so nothing pings |
| `generic` | Any `https`/`http` URL; method POST (default), PUT or PATCH; up to 20 headers | the envelope, signed (below) |

Chat messages are **English** for now (presets don't follow the UI language). Chat-tool URLs must be
`https`. **WhatsApp** is not offered: the WhatsApp Business API needs a Meta business account, approved
message templates and a per-conversation fee; a generic webhook into a provider (Twilio etc.) works.

### The generic webhook and its signature

Requests carry `Content-Type: application/json`, `User-Agent: lnk.by-notifications/1.0` and:

| Header | |
|---|---|
| `Lnkby-Event` | the event `id` (de-duplicate on it) |
| `Lnkby-Event-Type` | the event `type` |
| `Lnkby-Delivery` | the delivery id (differs per subscription; repeats on retries) |
| `Lnkby-Signature` | `t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>" with the secret>` |

The secret (`whsec_…`) is shown **once**, when the subscription is created or the secret is replaced
(**New secret** / `POST /notifications/subscriptions/{id}/rotate-secret`; the old one stops at once).
Verify with the raw body, and reject old timestamps:

```js
// Node.js (Express: app.post("/hook", express.raw({ type: "*/*" }), handler))
import crypto from "node:crypto";
function verify(rawBody, header, secret, toleranceSec = 300) {
  const parts = Object.fromEntries(header.split(",").map((p) => p.split("=")));
  const expected = crypto.createHmac("sha256", secret).update(`${parts.t}.${rawBody}`).digest("hex");
  const fresh = Math.abs(Date.now() / 1000 - Number(parts.t)) <= toleranceSec;
  return fresh && crypto.timingSafeEqual(Buffer.from(expected), Buffer.from(parts.v1 ?? ""));
}
```

```python
import hashlib, hmac, time
def verify(raw_body: bytes, header: str, secret: str, tolerance=300) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(","))
    mac = hmac.new(secret.encode(), parts["t"].encode() + b"." + raw_body, hashlib.sha256).hexdigest()
    return abs(time.time() - int(parts["t"])) <= tolerance and hmac.compare_digest(mac, parts.get("v1", ""))
```

## Delivery

* **Success:** any 2xx. **Permanent failure** (no retry): 4xx other than 408 and 429, an invalid
  target, a transform error. **Retry:** network errors, timeouts (15 s), 408, 429, 5xx.
* **Retries** after 1m, 5m, 30m, 2h, 6h and 12h (7 attempts in about 21 hours), then *failed*.
  `Retry-After` on 429/503 overrides the next wait (up to 24 h).
* **Log:** every delivery with status, attempts, last HTTP status, error, response excerpt (500
  characters), duration, and the event. Kept 30 days. **Retry** re-sends a failed or cancelled
  delivery with a fresh attempt budget. **Send test** sends a `notification.test` once, synchronously,
  and logs it (it doesn't count toward auto-disable).
* **Auto-disable:** a subscription whose deliveries have failed continuously for 3 days (and at least
  10 times in a row) is turned off with a reason; its pending deliveries are cancelled. The list shows
  a banner, and **Turn on again** (or saving it enabled) clears the streak. One success resets the
  streak. The pending deliveries of a subscription that is turned off are cancelled instead of sent.

## Form submissions

Every submission of a form page is **stored** (`form_submission`, owned by the landing-page domain; no
IP address is kept) and published as `form.submitted`, in one transaction. The visitor always gets
the thank-you page (500 only if the answers can't be stored).

* **Submissions** on a form page's card (Pages) shows them: a column per field, the relay status, CSV
  export (`GET /landingpages/{id}/submissions?format=csv`; cells starting with `= + - @` are prefixed with
  `'`), delete selected or all. Members of the organization can see them; the page's creator or an
  admin can delete them.
* **Submit URL (form relay).** If the page has a Submit URL and the plan has `form_relay`, the answers
  are delivered there by the worker, **byte-compatible with the earlier synchronous relay**: form-encoded
  POST (repeated keys for multi-values), JSON when the page's headers set `Content-Type:
  application/json`, or query parameters for GET; the page's headers are sent as configured. It is now
  retried like any delivery, and its status is shown per submission. It is not a subscription (it
  doesn't appear in Notifications or count toward the limit). Without `form_relay` the Submit URL is
  ignored and the answers are only stored.

## Limits and plans

`max_notification_subscriptions` (entitlement, `maxNotificationSubscriptions` in the API): subscriptions
per organization. Seeds: Free 1, Starter 5, Pro 25, Enterprise unlimited (`-1`); anonymous 0. It is a
billing feature (composable plans) and capped for member overrides. Reaching it blocks creating more;
existing ones keep working.

## Security

* **SSRF:** targets are resolved and dialed only on public addresses (no loopback, private/ULA,
  link-local including cloud metadata `169.254.169.254`, unspecified, multicast), also after redirects (at most 3) and DNS changes (checked at dial time);
  no proxy. `NOTIFY_ALLOW_PRIVATE_TARGETS=true` lifts this for development only.
* **Secrets** (chat webhook URLs, header values, the bot token, the signing secret) are never returned
  after they are saved: views mask them (`https://hooks.slack.com/…a1b2`, `••••••`), and a masked value
  sent back keeps the stored one. Logged errors redact URLs. **They are stored in plain text in the
  database for now; at-rest encryption (envelope encryption with a KMS key) is pending.**
* **Access:** members of an organization can read its subscriptions and logs; organization admins (and
  superadmins) create, change, test, rotate and delete. API tokens act with member rights, so they can
  read but not manage.

## Deploying

1. Apply migration `0043_notifications.sql` **before** deploying the code: the click counters' batch
   checks `notify.subscription`, so without the schema click recording fails.
2. Standalone: nothing else (in-process worker). Separate worker: `NOTIFY_WORKER=off` + `cmd/notifier`.
3. AWS: deploy the API and stats lambdas, then the notification drain lambda; give it internet access
   (NAT, above).

## Not yet

* WhatsApp (see Presets), e-mail as a destination.
* At-rest encryption of secrets.
* More events: router decisions, QR scans as their own type, page published, protection decisions.
  (Billing problems, router configuration problems and limits arrive as `system.alert`; team, access and
  plan changes as `org.activity`.)
* An `inbox` preset, to route other events into the inbox.
* Server-side i18n of chat messages (they are English).
* A UI for the raw outbox; per-subscription rate limits; ordering guarantees.
