# Requests with threads

Status: **implemented** (branch `feature/requests`, migration `0065_requests.sql`). Layer 2 of "inbox, help,
assistant"; builds on [INBOX.md](INBOX.md) (the inbox is the notification surface) and
[NOTIFICATIONS.md](NOTIFICATIONS.md) (events for Slack/Teams/webhooks).

## What it is

A **request** is a structured, asynchronous conversation about **one thing that needs a decision** — not chat.
It has a **type**, a **status**, a **comment thread** (both sides) and **Approve / Reject** buttons for the
people who decide. Where possible **Approve applies the change itself**, in the same transaction as the
decision, so nobody has to go and do it by hand afterwards.

```
             ┌──────── withdraw (requester) ───────▶ withdrawn
 pending ────┼──────── approve (decider) ──────────▶ approved   (the type's Approve hook ran)
             ├──────── reject (decider) ───────────▶ rejected
             └──────── 30 days without a decision ─▶ expired
```

Comments are allowed while the request is pending and after it is closed (a "thanks" or "why?"), but a closed
request is never reopened: ask again.

## Model (code `shared/service/requests`, tables in the public schema)

| Table | |
|---|---|
| `request` | id, org (NULL only for an account appeal), type, decider (`org_admins` / `superadmins`), status, requester, title (a one-line summary made by the type), payload (JSONB, the type's own shape), result (JSONB, what Approve did), parent (the request this one was forwarded from), decided by/at, expires at, closed at |
| `request_comment` | id, request, author (NULL = the system), kind (`comment` / `decision` / `system`), body (≤ 2000 chars) |

Requests are deleted with their organization (FK cascade); a deleted user's requests and comments stay, without
the author.

### The type registry

A type is a `requests.Type` registered in `requests.Register`: name, decider, how many may be pending per
requester, `Validate` (normalize the payload, check who may ask, make the title, the dedup key) and `Approve`
(apply the decision inside the decision's transaction; may forward a new request). New types plug in without
touching the service or the HTTP layer; the web adds a form and a payload view.

## Types

| Type | Who asks | Who decides | What Approve does |
|---|---|---|---|
| `more_capacity` | a **member** (not an admin) of the organization | the organization's **admins** | see below |
| `custom_plan` | an organization **admin** (or forwarded from `more_capacity`) | **superadmins** | applies the comps / plan the superadmin chose |
| `blocked_appeal` | any member (target / short code / organization), or the blocked user (their account) | **superadmins** | allows the value, or reactivates the account / organization |

### `more_capacity` — honest about what an admin can do

Payload `{meter, amount, reason}`; `meter` is one of the usage meters (`maxShortURLs`, `maxCampaigns`,
`maxLandingPages`, `maxRouters`, `maxApiTokens`, `maxSeats`, `maxNotificationSubscriptions`,
`maxBrandProtections`, `storageMb`), `amount` how many more (1–1,000,000).

**What org admins can change:** nothing that raises a meter. Every meter is an organization-wide count
enforced against `entitlement.ForOrg` (plan + overrides + grants). The org's override bundle and grants are
superadmin-only; admins can only set *member* overrides, which are capped at the org's value and aren't used by
the create paths. So an admin has exactly two honest options, and Approve offers them:

1. **Capacity already there** — if the meter has room for `amount` now (the admin upgraded the plan, freed
   some up, or the meter is unlimited), Approve just records it: `result.outcome = "capacity_available"`.
2. Otherwise Approve **forwards** it: a `custom_plan` request from the approving admin to superadmins is
   created in the same transaction (`parent` = this request, the needed limit prefilled, the member's reason
   quoted); `result.outcome = "forwarded"`, `result.forwardedTo = <id>`. When superadmins decide the forwarded
   request, a system comment and an inbox item tell the member.
   With `{"forward": false}` the admin approves without forwarding ("I'll upgrade the plan"):
   `result.outcome = "admin_upgrades"`; the web links to `/plan`.

An admin who needs more asks superadmins directly with `custom_plan` (or upgrades), so `more_capacity` from an
admin is refused with that hint.

### `custom_plan`

Payload `{limits: {meter: wanted total…}, budget, message}` (at least one limit or a message). Approve takes the
superadmin's choice in the decision body:

* `grants: [{feature, delta | flag, validUntil?, note?}]` — **superadmin comps** (`entitlement_grant`,
  `source_kind = 'superadmin'`, the same rows as *Organizations → ⚡ Limits → Grants*): they add to the plan and
  survive plan changes. Written in the decision's transaction, each with a `grant.created` audit entry.
* `plan: <id>` — moves the organization to an existing plan (e.g. a **special** plan made for it in the Plan
  catalog), like the superadmin plan override `PUT /organizations/:id/plan`: no charge, no subscription change.
* Neither: the decision is **recorded only**, and the result carries `followUp` links (Plan catalog, the org's
  Limits and Payments). That is the **interim flow** for prices: per-org discounts / fixed prices
  (`price_adjustment`, docs/BILLING.md "Personal price") are not built yet (`discountsFor` is a stub), so a
  price promise is written in the decision comment and applied by hand. This replaces the old "approve-request"
  e-mail workaround; when personal prices land, `custom_plan` Approve gets an `adjustment` field.

### `blocked_appeal`

Payload `{kind, value, explanation}`, `kind` one of:

| kind | value | Approve |
|---|---|---|
| `target` | the refused URL | `blocked_attempt` → `allowed` (Moderation's **Allow**, reviewer = the superadmin, note = "appeal <id>"): screening lets it through from now on |
| `shortcode` | the refused short code | the same, for a brand-reserved code |
| `account` | — | the requester's account `blocked` → `active`, its flagged-attempt counter reset to 0 (else the next flag re-blocks at once) |
| `organization` | — | the active organization `blocked` → `active` |

The value must match a logged block that is still `blocked`, or the account / organization must be blocked:
there is nothing to appeal otherwise. The refusal message keeps "…email X to appeal" (the e-mail fallback works
for anonymous users and when the web isn't used); the web shows an **Appeal** button next to it that opens this
form prefilled.

**Blocked accounts** are refused everywhere (403 "account blocked"); the `/requests` routes are the one
exception for an account in status `blocked` (not `cancelled` / `deleted`): it may list and read **its own**
requests, file an `account` appeal, comment on and withdraw its own. The blocked-account screen offers "Appeal".

## Permissions

| | requester | deciders | anyone else |
|---|---|---|---|
| see the request and its thread | ✓ | ✓ | 404 |
| comment | ✓ | ✓ | 404 |
| withdraw (pending only) | ✓ | — | — |
| approve / reject (pending only) | **never their own** | ✓ | — |

Deciders: `org_admins` = the admins of the request's organization (membership role `admin`, checked at the
time of the action); `superadmins` = every superadmin. Superadmins don't see org-admin requests (they are the
organization's business). Lists: **My requests** (I asked) and **To decide** (addressed to me: all organizations
I administer, plus superadmin requests when I am one).

## Notifications and audit

Every event notifies **the other side** through the inbox (one `user` item per recipient, `link` =
`/requests/<id>`, `source` = the event name, so it can be muted like an alert type) and, for requests of an
organization, publishes an event to its notify subscriptions:

| Event | Inbox recipients | notify event |
|---|---|---|
| created | deciders (not the requester) | `request.created` |
| comment | requester + deciders, except the author | `request.commented` |
| approved / rejected | requester (+ the member of a forwarded request) | `request.decided` |
| withdrawn | deciders | `request.decided` (status `withdrawn`) |
| expired | requester | — |

Audit entries (`audit.Record`, same transaction): `request.created`, `request.commented`, `request.withdrawn`,
`request.approved`, `request.rejected` (+ whatever Approve did: `grant.created`, `moderation.allowed`,
`user.reactivated`, `org.reactivated`), object type `request`.

## Limits (anti-spam)

* At most **3 pending requests per requester per type**, and one pending per dedup key (same meter; same
  blocked value) — a second one is refused with a link to the first.
* Title ≤ 200, reason / message / explanation / comments ≤ 2000 characters; at most 200 comments per request.
* Pending requests expire after **30 days**.

## Retention

Closed requests (approved, rejected, withdrawn, expired) are deleted **365 days** after closing, with their
thread. The expiry and the purge run in `requests.Maintain`, called hourly by the standalone server's
`REQUESTS_INTERVAL` loop (default `1h`, `0`/`off` disables). AWS: not scheduled yet — listed in
[AWS_TODO.md](AWS_TODO.md).

## API

| Route | |
|---|---|
| `GET /requests?box=mine\|decide&status=&type=&limit=&offset=` | list, newest first |
| `GET /requests/summary` | `{toDecide, mineOpen}` (the sidebar badge) |
| `GET /requests/{id}` | the request, its thread and what the caller may do (`canComment`, `canWithdraw`, `canDecide`) |
| `POST /requests` | `{type, payload}`; the organization is X-Org-Id |
| `POST /requests/{id}/comments` | `{body}` |
| `POST /requests/{id}/withdraw` | |
| `POST /requests/{id}/approve` | `{comment?, ...type params}` (`forward`; `grants`, `plan`) |
| `POST /requests/{id}/reject` | `{comment?}` |

## Web

`/requests` (tabs **My requests** / **To decide**, a pending-count badge in the sidebar for deciders),
`/requests/:id` (the thread, Comment, Withdraw, Approve / Reject with the type's options). Entry points: the
usage meter's "Ask an admin of <org>" → **Request more** (prefilled `more_capacity`), the Plan page → **Ask for
a custom plan**, the refused-URL / reserved-code error → **Appeal**, the blocked-account screen → **Appeal**.
Inbox items of requests open the request.

## Later types

* `access` — ask an org admin to join an organization / for a role.
* `support` — a question to support, with a handover from the help assistant (`feature/help-assistant` adds the
  hook): decider `superadmins`, Approve = "resolved", no side effect. Adding it is one `Register` call plus a
  form; the thread, notifications and audit come for free.
* Price adjustments in `custom_plan` once `price_adjustment` exists; e-mail notification of request events with
  the inbox e-mail digest.
