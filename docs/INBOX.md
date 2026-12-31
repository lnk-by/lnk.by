# Inbox and system alerts

Status: **implemented** (branch `feature/inbox-alerts`, migration `0063_inbox_alerts.sql`). Layer 1 of
"inbox, help, assistant". Builds on [NOTIFICATIONS.md](NOTIFICATIONS.md) (the notify module, its outbox and
worker) and [USAGE.md](USAGE.md) (usage meters).

## What it is

An **in-app inbox**: a 🔔 bell in the top bar with an unread count, a dropdown with the latest items and an
`/inbox` page. It tells users about problems and approaching limits **without** them having to set up
Slack, Teams or a webhook first.

It is **not chat**: items are one-way, there are no replies or threads (that is "Requests", below). An item
has a severity (`info`, `warning`, `problem`), a short title, a one-line body and a link to the screen where
the user can fix it (`/plan`, `/?focus=<key>`, `/api-tokens`, `/pages/<id>`…).

## Where items come from

1. **System alerts** (this layer): deterministic rules run by a periodic job, and for one organization
   right after a user's action changed it (below, "Instant re-check"). Each alert is
   published as a `system.alert` event into notify's ordinary pipeline. The worker delivers every
   `system.alert` to the organization's **inbox** (a built-in delivery, no subscription needed) **and** to
   the organization's subscriptions that chose `system.alert` (Slack, Teams, Telegram, Discord, webhook),
   filtered by CEL as usual (`data.severity == "problem"`, `data.key.startsWith("billing.")`).
2. **Announcements**: a superadmin posts an `info`/`warning` item to every user
   (`POST /inbox/announcements`). They are inbox items only (not notify events: they belong to no org).

## Recipients

Subscriptions belong to an organization; inbox items are addressed inside it:

| Audience | Who sees it |
|---|---|
| `admins` | the organization's admins (superadmins count as admins, as for usage meters) — billing, limits |
| `members` | every member — router and content problems, links about to expire or out of clicks |
| `user` | one member |
| `user_admins` | one member with the organization's admins in copy — the owner of an API token that is about to expire (an owner who is also an admin gets it once) |
| `everyone` | every signed-in user, any organization — superadmin announcements (no organization) |

`GET /inbox` returns the items of the **active organization** (X-Org-Id) the caller may see, plus their
personal items and announcements. A member never sees another organization's items or admin-only items.

**Mute:** a user can mute an alert type (`router.dead_target`, `usage.high`…) for themselves
(`POST /inbox/mute {key}` / `POST /inbox/unmute`). Muted types are hidden from their bell and list; the org's
Slack/Teams subscriptions are not affected (those are the admins' choice, by filter).

## Read state and retention

* Read state is **per user** (`notify.inbox_read`): one user reading an item doesn't mark it for others.
  `POST /inbox/{id}/read`, `POST /inbox/read-all`.
* A **resolved** alert stays in the list marked "Resolved" and no longer counts as unread.
* Items are kept **90 days**, then deleted by the notify worker's hourly purge (the same pass that trims the
  delivery log) — except the item of an alert that is still open, which stays as long as the problem does.
  Resolved alert state older than 90 days goes too.

## How it plugs into notify

The inbox lives **inside the notify module** (schema `notify`), so the boundary rules hold: no code outside
`shared/service/notify` touches `notify.alert`, `notify.inbox_item`, `notify.inbox_read`, `notify.inbox_mute`;
the rules package and the HTTP routes call the public API (`notify.SyncAlerts`, `notify.ListInbox`, …).

```
 shared/service/alerts (rules, every 15m + Touch)     shared/service/notify
 ─────────────────────────────────────                ─────────────────────────────────────────
 rule.Eval → []notify.Alert   ──SyncAlerts──▶  notify.alert (one row per org × key × subject)
                                                    │ raise: + outbox system.alert (same tx)
                                                    │ resolve: alert + its inbox items resolved
                                                    ▼
                                               worker dispatch ─▶ notify.inbox_item  (built-in "inbox" delivery)
                                                               └▶ notify.delivery    (subscriptions: Slack, …)
```

### Dedup, resolve, re-raise

* **One open alert per (organization, alert key, subject)**; the subject is what it is about (a router id, a
  link key, a meter name, `""` for the whole organization). A rule run that finds the same condition again
  only refreshes the stored text: no new item, no new Slack message.
* **Auto-resolve:** when a rule run no longer reports an open alert, it is resolved (the alert row and its inbox
  items get `resolved_at`). A rule that fails to run resolves nothing.
* **Cool-down (24 h):** if the condition comes back within 24 hours of being resolved, the alert is quietly
  reopened (same item, no new notification) — flapping doesn't spam. After the cool-down it is raised again:
  a new item and a new event.

### Text and languages

The server writes English title/body (they go to Slack/Teams as is) and the parameters (`params`) of the
message. The web renders known alert keys from the parameters in the user's language (`web/src/lib/inbox.ts`)
and falls back to the stored English text for anything it doesn't know.

## The alert catalogue

Rules live in `shared/service/alerts` (one file per area), run in order; each reports the current conditions of
one key.

| Key | Severity | Audience | Subject | Condition | Link |
|---|---|---|---|---|---|
| `router.dead_target` | problem | members | router | an active router's rule or fallback points to a deleted, cancelled or expired link (the redirect skips it) | the link using the router (`/?focus=<key>`) or its page (`/pages/<id>`) |
| `router.unreachable_rule` | warning | members | router | an auto router's rule can never match: it follows a rule without a condition, or its condition doesn't compile | same |
| `router.split_over_100` | warning | members | router | the traffic shares of one group of rules add up to more than 100 % (possible through the API) | same |
| `router.loop` | problem | members | router | following rules from this router leads back to it (the redirect stops at the loop) | same |
| `usage.high` | warning | admins | meter | a usage meter is at 80–99 % of its limit | `/plan` (+ 🎁 invite when the formula rewards that meter) |
| `usage.full` | problem | admins | meter | a usage meter is at 100 %: the next create is refused | `/plan` (+ 🎁 invite) |
| `link.click_limit_reached` | warning | members | link | a link used up its **total** click limit | `/?focus=<key>` |
| `links.expiring` | info | members | — | active links that expire within 7 days (one item per organization, with the count). Not on the Free plan: its links all expire after 30 days, so the item would always be there | `/?focus=<key>` for one link, else `/` |
| `api_token.expiring` | warning | user_admins (the token's owner, admins in copy) | token | an API token expires within 7 days | `/api-tokens` |
| `billing.past_due` | problem | admins | — | the subscription is past due (a renewal payment failed; retries pending) | `/plan` |
| `billing.cancel_at_end` | warning | admins | — | the subscription is set to end at the period end, within 7 days | `/plan` |
| `billing.term_ending` | info | admins | — | a fixed-term subscription's last paid period ends within 7 days | `/plan` |
| `preview.failing` | info | members | — | link previews that failed to refresh 3 times in a row (one item per organization) | `/?focus=<key>` for one link, else `/` |
| `link.target_down` | problem | members | link | a monitored link's target is down (cause, and whether visitors get a backup or the unavailable page; docs/LINK_HEALTH.md) | `/?focus=<key>` |
| `link.target_unverifiable` | warning | members | link | a monitored link's site refuses automated checks (401/403/429 after a browser-like retry) | `/?focus=<key>` |
| `health.bonus_slot` | info | members | — | the organization has referral bonus monitoring slots it hasn't used | `/monitoring` |
| `health.monitoring_stopped` | warning | members | host | free (shared) monitoring of a host ended; keep it with a slot (resolves when monitored again, or after 30 days) | `/monitoring` |

Usage meters are the ones of `GET /organizations/:id/usage` (docs/USAGE.md); unlimited meters never alert.
Only active organizations are checked.

### Not implemented (yet)

* **Router target out of clicks:** a router hop doesn't enforce the picked link's own limits (docs/FLOWS.md),
  so a branch to an exhausted link still works — not a problem to report.
* **Daily/hourly click limits:** transient; `link.limit_reached` already reports them per period.
* **Conditions that can never match** beyond the two cheap cases above (e.g. `country == "XX"`): would need a
  CEL satisfiability check.
* **A landing page linking to a missing short link:** pages hold links as free text in their configuration;
  finding them reliably needs a parser of every template. Later.
* **Preview that failed on creation:** only refresh failures are counted (`link_preview.failed_runs`).

## Where the job runs

| Deployment | How |
|---|---|
| Standalone server | `ALERTS_INTERVAL` (default `15m`; `0`/`off` disables it and the instant re-check): a goroutine like the billing renewal loop. Several servers may run it: `SyncAlerts` locks per rule key, so a condition raises once. |
| AWS | not scheduled yet. It would be a lambda (or the notify drain lambda's handler) calling `alerts.RunOnce` on an EventBridge `rate(15 minutes)` rule, like `aws_notify_drain_schedule`. No infra change in this branch; tracked in [AWS_TODO.md](AWS_TODO.md). The instant re-check is off on Lambda (below). |

The periodic run is what catches changes nobody makes: time passing (links and tokens about to expire,
a period ending), clicks using up a limit, a failed renewal. 15 minutes keeps those reasonably fresh at a
cost of ~2 queries per active organization per run (usage) plus one per rule.

## Instant re-check

Alerts an action causes (or clears) shouldn't wait for the next periodic run: creating the campaign that
fills the Free plan should show `usage.full` at once, deleting it should resolve it, cancelling a link that a
router points to should raise `router.dead_target`.

* **Trigger.** Code that changes an organization calls `orgchange.Changed(org)` (`shared/service/orgchange`, a
  hook with no dependencies, so no service imports `alerts`). `server/main.go` registers `alerts.Touch` as its
  handler; with none registered (tests, Lambda) it does nothing.
* **Who calls it.**
  * the API, after a **successful** (2xx) `POST`/`PUT`/`PATCH`/`DELETE` of `/shorturls…` (create, edit —
    target, expiry, limits, router —, delete, claim, bulk create, CSV import: one request, one touch),
    `/campaigns…`, `/landingpages…` (not a visitor's `submit`/`exit`), `/routers…`, `/apitokens…`,
    `/notifications/subscriptions…`, `/uploads…`, `/documents`, `/images` — for the active organization
    (X-Org-Id) — and of `/organizations/:id/…` and `/admin/organizations/:id/…` (members, plan, grants,
    overrides, status, fixed term) for the organization in the path (`orgChangeMiddleware` in
    `shared/httpapi/orgchange.go`). It sits in the request rather than in the services because a delete
    doesn't know the item's organization there (a superadmin's scope is nil);
  * the services that also change outside a request: `billing.Checkout`, `HandleEvent` (provider webhooks,
    the fake provider), `Cancel`, `Resume`, `SetTerm`, `RemoveTerm`, `Refund`, each renewal of `RenewDue`;
    `invitation.Accept`; `organization.SetPlan`.
* **Debounce.** Touches of one organization within **3 s** (`TouchDelay`) are one run, 3 s after the first
  touch; a touch while that organization's run is going schedules exactly one more run after it (the run may
  have read the old state). A bulk import of 500 links is one run.
* **The run.** `alerts.RunOrg(org)`: every rule with its queries limited to that organization, synced with
  `notify.SyncOrgAlerts` — the same raise / refresh / cool-down / resolve and the same `system.alert` events as
  the periodic run, but only that organization's alerts are touched (the periodic sync treats its findings as
  the complete set of every organization; a per-organization one must not resolve others'). It takes the same
  per-key lock, so it never races the periodic run.
* **Never in the way.** Runs are in background goroutines, at most 4 at a time (`TouchParallel`), 30 s each
  (`TouchTimeout`); a failing or panicking rule is logged. The action never waits for it and its response
  doesn't depend on it.
* **Not covered** (the periodic run catches them): a superadmin editing another organization's item from an
  all-organizations list (the active organization is re-checked, not the item's); plan catalog edits and
  per-customer overrides (they change many organizations); time passing.
* **Lambda.** No long-lived process: a goroutine started for a request is frozen with the function after
  the response, and running the rules inline would slow the user's request. So the Lambda functions don't
  register a handler and rely on the scheduled run (AWS_TODO.md has the queue-based option if that's too
  slow).
* **Tests** wait for it with `alerts.Flush()` (starts every scheduled run now and waits until idle).

The worker (in-process, `cmd/notifier` or the drain lambda) turns the events into inbox items, so on AWS the
inbox fills as soon as the job is scheduled.

## API

| Route | |
|---|---|
| `GET /inbox?unread=true&severity=problem&before=<cursor>&limit=50` | items, newest first; `nextBefore` pages |
| `GET /inbox/unread-count` | `{count}` (the bell; polled every 60 s while the tab is visible) |
| `POST /inbox/{id}/read`, `POST /inbox/read-all` | per-user read state |
| `GET /inbox/mutes`, `POST /inbox/mute`, `POST /inbox/unmute` | `{key}` per-user mute list |
| `POST /inbox/announcements` | superadmin: `{severity, title, body, link}` to every user |

All need a signed-in user; the organization's items need X-Org-Id (membership checked as everywhere).

## Later steps

1. **E-mail digest** (after SES is set up, docs/AUTH.md mailer): a daily e-mail of unread `warning`/`problem`
   items per user, opt-out per user; `problem` items of `admins` audience could also go at once. Built from the
   same inbox rows (unread, not muted, not resolved), so no new producer is needed.
2. **Requests with threads**: implemented, see [REQUESTS.md](REQUESTS.md). Its personal items (`audience
   user`, `source` `request.*`, `link` `/requests/<id>`) come from `notify.NotifyUsersTx`; an item about an
   appeal of a blocked account has no organization (migration 0065 relaxed `inbox_item_org_check`).
3. **Help / assistant**: contextual help that can also post into the inbox (e.g. "Need a hand with routers?").
4. An `inbox` subscription preset, so an organization can route other events (form submissions, link
   changes) into the inbox too; per-org mutes by admins; a "snooze" per item.
