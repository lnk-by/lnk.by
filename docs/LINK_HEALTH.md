# Link health monitoring and failover

Status: **implemented** on branch `feature/link-health` (migration `0069_link_health.sql`). All numbers below
are placeholders the product owner will tune; they live in plan entitlements, platform settings or env
vars, never in code paths.

"Links that never break": lnk.by checks the pages short links lead to, tells the organization when a target
stops working, and — when the link has backup URLs — sends visitors to a working backup until the target
recovers.

## Goals

- **Paying more = more monitoring.** More monitored hosts and shorter check intervals on dearer plans; Free
  gets none (but can earn some by inviting paying friends).
- **Quota unit = host.** One monitored host covers every link of the organization whose target is on that
  host. Customers think in sites ("monitor shop.example.com"), and one host check answers for all of them.
- **One check serves everyone.** Checks are deduplicated per host and per URL across all organizations.
- **The redirect stays one query.** The failover decision is precomputed into a column the existing redirect
  lookup already reads; no extra round trip per click.
- **Never an SSRF.** The checker goes through the same public-address guard as webhooks and form relays.
- **Multi-node safe.** Several servers (or lambdas) may run the checker; every due target is checked once.

## Concepts

| Term | Meaning |
|------|---------|
| **host** | the lower-cased host name of a link's target (`shop.example.com`; no port, no `www.` folding). Stored on `shorturl.target_host` (a generated column). |
| **slot** | one host an organization monitors with its own quota (`health_host_sub`). |
| **sponsor** | an organization whose slot covers a host (active org, within its quota). |
| **coverage** | why an organization's links on a host are monitored: `own` (its slot), `gift` (another organization's slot, see "Shared monitoring"), `house` (kept on by us, see "When a sponsor stops"), or none. |
| **target** | a thing the checker checks: a **host** check (the host's root URL) or a **url** check (one link target or backup URL). `health_target`, one row per host / URL for the whole platform. |
| **state** | `unknown` (not checked yet), `up`, `down` (a failover cause, confirmed), `unverifiable` (401/403/429: can't tell). |
| **cause** | why a target is down: `unreachable`, `failing`, `gone`, or `unverifiable`. |

## Entitlements (the plan formula)

Two new capabilities on the entitlement tree (docs/ENTITLEMENTS.md), shown in the plan screens, the bundle
editors and "Build your own plan" like the others:

| Column / JSON | Kind | Root (floor) | Free | Starter | Pro | Enterprise | Composable options (USD/month) |
|---------------|------|------|------|---------|-----|------------|------------------------------|
| `max_monitored_hosts` / `maxMonitoredHosts` | count, grantable | 0 | 0 | 3 | 10 | 50 | 0 free · 10 $1 · 25 $2 · 50 $3 |
| `health_check_minutes` / `healthCheckMinutes` | minutes (lower = more) | 60 | 60 | 15 | 5 | 1 | 60 free · 15 $1 · 5 $3 · 1 $8 |

- `max_monitored_hosts` is enforced when a host is added (403 "monitored host quota of N reached"); -1 =
  unlimited (superadmin comps only — not composable). A usage meter (`maxMonitoredHosts`) shows it with the
  usual Upgrade / 🎁 invite buttons, and `usage.high` / `usage.full` alerts come for free.
- `health_check_minutes` is the **shortest** interval the organization's hosts are checked at. A new
  billing feature kind `minutes` (>= 1, lower = more) mirrors `days` (preview refresh).
- After a downgrade nothing is deleted: the organization's oldest slots up to the new quota stay active, the
  rest are marked *over quota* (shown on the Monitored hosts page) and stop sponsoring until the quota
  grows again or the organization removes some.

## Referral prize: invite a paying friend → one more monitored host

The referral formula (docs/REFERRALS.md) gets a per-friends step: `perReferrals.max_monitored_hosts = 1`
(+1 host for every active paying referral), ceiling 10. It reuses the additive grant layer, so the bonus
slot shows 🎁 on the meter, in the limits grids and in the referral terms ("🎁 +1 monitored host for every
paying friend") without new code paths.

When an organization has bonus host slots it hasn't used, the alert job raises **`health.bonus_slot`**
(info, members — any member may take a slot): "You earned a monitored host 🎁 — choose which site to monitor", linking to
`/monitoring`, where the admin picks a host from the list of hosts their links use. The alert resolves by
itself once the slot is used (or the bonus ends).

**Value check.** The step is valued like the others: one host at the dearest composable step (0→10 for $1
= 10¢) per referral of a $9 minimum payment = 1.11 % of the payment. The default formula was at 34.93 % of
the 35 % limit, so the default `referral.max_value_percent` is raised to **37** (default formula now
36.04 %). Migration 0069 changes the stored formula only if it is still the untouched 0064 seed. *Open
question 1.*

## Creating or editing a link

The link form has a **Monitoring** section (for an organization that may monitor — quota above 0, bonus
included — and for links with a web target, not a landing page or router):

- **"Monitor this link's site (host)"** checkbox:
  - already covered by the organization's own slot → checked, read-only, "shop.example.com is monitored by
    your organization";
  - covered as a gift → checked, read-only, "🎁 Monitored for free — on us";
  - not covered, a slot is free → unchecked; checking it takes a slot on save;
  - not covered and no slot free → disabled with the limit nudge (`LimitNudge`: Upgrade / 🎁 invite a
    friend).
- **Backup URLs** (ordered, up to 5): validated like targets (web address, public host, URL-risk
  screening).
- **"Show a 'temporarily unavailable' page when no backup works"** (off by default: the visitor is then
  redirected to the original target as usual).

`GET/PUT /shorturls/{key}/health`. Removing a host from monitoring happens on the Monitored hosts page
(it affects every link on that host): organization admins, or the member who added it.

The **create form** shows the same facts in one line under the target as it is typed (`GET
/monitoring/coverage?target=`, debounced): "✅ shop.example.com is monitored", "🎁 … monitored for free — on
us", a "Monitor shop.example.com" checkbox when a slot is free (the slot is taken right after the link is
created: a slot needs a link on the host), or the upgrade / invite nudge. On the Free plan the line is a quiet
hint, not a nag.

HTTP API (all in the selected organization, any member):

| Route | |
|---|---|
| `GET /monitoring/hosts` | quota (`limit`, `plan`, `bonus`, `used`, `intervalMinutes`, `slotFree`) + hosts (slots, gifts, house, not monitored, stopped gifts) |
| `POST /monitoring/hosts {host}` | take a slot (403 "monitored host quota of N reached for plan P" / "link monitoring is not available on plan P"; 400 without an active link on the host) |
| `DELETE /monitoring/hosts/{host}` | give it back (admins, or who added it) |
| `GET /monitoring/coverage?target=` | how a target's host is / would be monitored |
| `GET /link-health` | monitored links with status (Links list badges, "Broken links" filter) |
| `GET/PUT /shorturls/{key}/health` | a link's backups, unavailable-page switch, status and coverage; `monitor: true` takes a slot when not covered |

## Shared monitoring = a free gift

If **at least `health.share_min_orgs` (3) distinct organizations** link to a host and some *other*
organization sponsors it, this organization's links on that host are monitored **for free, without using a
slot**. The UI shows it happily: 🎁 "Monitored for free — on us". Who sponsors it is never revealed, nor how
many organizations link there.

Below the threshold nothing is shared: monitoring needs the organization's own slot. This avoids a leak
(with 2 organizations, a free gift would tell one that the other links there — and monitors it).

Free riders get the sponsor's interval: a host is checked at the **shortest** interval of its sponsors.
(Gifts never shorten it.)

## When a sponsor stops

A sponsor stops when its slot is removed, its quota drops below its slot count (downgrade, bonus ended), the
organization is closed or blocked, or its last link to the host is gone.

- If the host is **popular** — at least `health.house_min_orgs` (5) organizations link to it — we keep
  checking it **on the house**, silently, at `health.house_interval_minutes` (60). Free riders notice
  nothing (they still see 🎁). It stays on the house while it stays popular.
- Otherwise the checks stop and each organization that had it as a gift gets
  **`health.monitoring_stopped`** (warning, members): "Monitoring of shop.example.com stopped — keep it with
  one of your slots", linking to `/monitoring` (where the host shows "Free monitoring stopped" with a
  Monitor button, or the upgrade / invite nudge when no slot is free). The alert resolves when the organization takes a slot for it, monitoring comes back, or
  after 30 days.

## What a check is

Per target, with a bounded redirect chain (at most 5 hops, each hop through the guard):

1. `HEAD` the URL. If the answer is a failure (405, 501, a 404 or a 5xx — many frameworks answer HEAD on a
   GET-only route with 404 or 405), or the request fails in a way that is not a network error (a malformed
   response, a protocol error), retry once with `GET` (body discarded, at most 64 KB read). A working target
   costs one HEAD; only failures cost a second request.
2. If the status is 401, 403 or 429, retry once with `GET` and browser-like headers (a common browser
   User-Agent, `Accept: text/html…`, `Accept-Language`) — many sites refuse HEAD or bots but serve browsers.
3. Classify the final answer:

| Outcome | Shown as | Cause | Failover |
|---------|----------|-------|----------|
| DNS failure, connection refused / reset, timeout, TLS error, blocked address | "Site unreachable" | `unreachable` | yes |
| 5xx | "Site failing" | `failing` | yes |
| 404, 410 | "Page no longer exists" (the site is fine) | `gone` | yes |
| 401, 403, 429 (after the browser-like retry) | "Can't verify" — bot protection or a login page | `unverifiable` | **no** — warning only |
| other 4xx | "Page error (HTTP n)" | `gone` | yes |
| 2xx, 3xx at the end of the chain | up | — | — |

A **host** check (the host's root, `https://host/`) only judges the site: `unreachable` and `failing` count;
any 4xx at the root still proves the site answers, so it is "up" for the host (pages are judged by url
checks).

**Confirmation.** A target becomes `down` only after `HEALTH_FAIL_THRESHOLD` (3) consecutive failures and
`up` again after `HEALTH_RECOVER_THRESHOLD` (2) consecutive successes; `unverifiable` after the same number
of 401/403/429 answers. While failures are being confirmed the target is re-checked after
`HEALTH_RETRY_SECONDS` (60) instead of its interval, so "down" is known within a few minutes.

**What is checked how often.**

- Host checks at the host's interval (shortest sponsor interval; the house interval on the house).
- URL checks (each distinct link target of covered links, and each backup URL) every
  `health.url_interval_factor` (4) × the host's interval, at most `health.url_cap_per_host` (20) URLs of
  one host per checker round (the rest wait for the next round), so a host with thousands of links isn't
  hammered.

A link's **status** combines both: down if its host is unreachable/failing or its own URL is down; can't
verify if its URL is unverifiable; up when both are up; unknown before the first check.

## Failover

Each link may have an ordered list of backup URLs (`link_failover.backups`) and the "temporarily unavailable
page" switch. When the link is monitored and its status is **down** (a failover cause, not
`unverifiable`):

- the first backup whose own URL check is `up` is used;
- none is up → the branded "temporarily unavailable" page (503, `Retry-After: 300`) if the link asks for it,
  otherwise the normal redirect to the target.

When the target recovers, the link switches back.

**The redirect path doesn't change cost.** The checker writes the decision into `shorturl.failover` (NULL =
normal, `''` = show the unavailable page, otherwise the backup URL) whenever a state, a backup list or a
coverage changes. `RetrieveValidSQL` — the redirect's one lookup — reads that column with the rest of the
row; the redirect handler substitutes the destination (for plain target links; landing-page and router links
have no target to fail over). UTM passthrough applies to the backup like to the target.

## Alerts and events

| What | Channel |
|------|---------|
| `link.down` / `link.recovered` events (data: link, host, cause, HTTP status, the backup in use) | notification subscriptions (webhook, Slack, Teams, Telegram, Discord), filterable by CEL like the other events; published by the checker on each confirmed state change of a monitored link |
| `link.target_down` (problem, members, per link) | inbox + `system.alert`; resolves (= recovered) when the link is up again |
| `link.target_unverifiable` (warning, members, per link) | inbox + `system.alert` |
| `health.bonus_slot` (info, members) | inbox: choose a host for the earned slot |
| `health.monitoring_stopped` (warning, members, per host) | inbox: a gift ended |

The checker touches the organizations whose links changed state (`orgchange.Changed`), so the inbox follows
within seconds on the standalone server; otherwise the 15-minute alert run picks them up.

## UI

- **Links list**: a status badge next to monitored links (🩺 monitored and fine, ⚠️ can't verify, 🛑 down;
  the tooltip says the cause, whether visitors get a backup / the unavailable page, and 🎁 for free
  monitoring) and a **Broken links** status filter (down + can't verify). One request: `GET /link-health` (the organization's
  monitored links and their status).
- **Link details** (link editor): health status, cause, last check and HTTP status, coverage (own / 🎁 gift).
- **Monitored hosts** (`/monitoring`, sidebar): the meter (used / quota, 🎁 bonus), the check interval, the
  organization's slots (status, links, over-quota marker, remove), hosts monitored as gifts (🎁 "on us"), and
  the hosts the organization's links use that aren't monitored yet, each with "Monitor" (or the limit nudge).

## Data model (migration 0069)

```sql
shorturl.target_host   TEXT GENERATED ALWAYS AS (lower(host of target)) STORED   -- + index
shorturl.failover      TEXT            -- NULL normal | '' unavailable page | backup URL (checker-maintained)

link_failover   (key PK → shorturl ON DELETE CASCADE, backups TEXT[], unavailable_page BOOL, updated_by, updated_at)
health_host_sub (organization_id, host, created_by, created_at, active BOOL)   PK (organization_id, host)
health_target   (id, kind 'host'|'url', host, url, interval_seconds, next_check_at, claimed_by, claimed_at,
                 state, cause, last_status, last_error, last_checked_at, last_change_at, fails, oks,
                 chain JSONB, elapsed_ms, on_house, created_at)   UNIQUE (kind, url)
health_link     (key PK → shorturl ON DELETE CASCADE, organization_id, host, coverage)   -- monitored links
health_gift     (organization_id, host, since, stopped_at)   PK (organization_id, host)
```

`health_link` and the url targets are **derived** data: the reconciler (below) rebuilds them from slots,
links and backups. `link_failover` and `health_host_sub` are what users set.

## The checker engine

Plain goroutines and `net/http` — Go's network poller is already non-blocking, so thousands of in-flight
checks cost goroutines (a few KB each), not threads; no async library is needed.

- **Claim** (each round, every `HEALTH_TICK` = 15 s): one statement claims a batch of due targets and pushes
  their `next_check_at` ahead, so no other node takes them:

  ```sql
  UPDATE health_target SET claimed_by = $node, claimed_at = now(), next_check_at = now() + interval
   WHERE id IN (SELECT id FROM (SELECT id, kind, row_number() OVER (PARTITION BY host, kind ORDER BY next_check_at) AS n
                                  FROM (SELECT id, kind, host, next_check_at FROM health_target
                                         WHERE next_check_at <= now() ORDER BY next_check_at LIMIT $batch*2
                                         FOR UPDATE SKIP LOCKED) c) r
                 WHERE kind = 'host' OR n <= $urlCap LIMIT $batch)
  RETURNING …
  ```

  the pattern of the notify outbox and billing renewals. A node that dies mid-round loses nothing: its
  targets come due again after one interval.
- **Check**: bounded concurrency (`HEALTH_CONCURRENCY`, 32), **one in-flight request per host** with at
  least `HEALTH_HOST_SPACING` (1 s) between requests to the same host, short timeouts (10 s per request, 5 s
  to connect, 5 s TLS), keep-alive connection reuse across rounds (one shared transport).
- **Write**: the result, counters and state; on a confirmed change → recompute `shorturl.failover` for the
  affected links, publish `link.down` / `link.recovered` per monitored link, touch the organizations.
- **Reconcile** (every `HEALTH_RECONCILE_INTERVAL`, 5 min, and a few seconds after a user changed slots, a
  link's backups, or a monitored link): under a Postgres advisory lock (one node at a time; the others skip)
  it validates slots against quotas, computes host intervals, coverage, gifts and the house rule, rebuilds
  `health_link`, adds/removes url targets, and recomputes failover for every monitored link. Touches are
  debounced (2 s) and at most one per 10 s; every change to an organization's data (`orgchange`) touches it.
- **The host check** requests the root of the origin of one of the host's links (an `https` one when there
  is), port included: `https://shop.example.com/`, `http://intranet.example:8080/`. Any answer below 500
  means the site is up (a 404 on `/` is fine); the pages themselves are the url checks.

**SSRF.** Every request (and every redirect hop) dials through `netguard`: the host is resolved by the
checker, and loopback, private, link-local (cloud metadata), CGNAT, multicast and reserved addresses are
refused (cause `unreachable`, "blocked address"). Adding a host that is not public is refused up front. When
the platform allows internal link targets (`url.internal_targets` / `URL_INTERNAL_TARGETS=on`, an intranet
deployment), loopback and private addresses are allowed for the checker too — link-local/metadata addresses
never are.

## Configuration

Env vars (standalone server, `server/.env.example`):

| Var | Default | Meaning |
|-----|---------|---------|
| `HEALTH_CHECKS` | `on` | `off` disables the checker loop on this node (the API and the redirect still honour stored failover) |
| `HEALTH_TICK` | `15s` | how often a node claims due targets |
| `HEALTH_BATCH` | `200` | targets claimed per round |
| `HEALTH_CONCURRENCY` | `32` | checks in flight per node |
| `HEALTH_HOST_SPACING` | `1s` | minimum gap between two requests to one host |
| `HEALTH_TIMEOUT` | `10s` | per request |
| `HEALTH_FAIL_THRESHOLD` / `HEALTH_RECOVER_THRESHOLD` | `3` / `2` | consecutive results to change state |
| `HEALTH_RETRY_SECONDS` | `60` | re-check delay while a failure is being confirmed |
| `HEALTH_RECONCILE_INTERVAL` | `5m` | full reconcile |

Platform settings (System settings): `health.share_min_orgs` (3), `health.house_min_orgs` (5),
`health.house_interval_minutes` (60), `health.url_interval_factor` (4), `health.url_cap_per_host` (20).

**AWS**: `aws/health/check` — a scheduled lambda (EventBridge `rate(1 minute)`) that runs a reconcile (skipped
when another invocation holds the advisory lock) and checker rounds until nothing is due or shortly before its
deadline; `HEALTH_*` tune it like the server (`HEALTH_CHECKS` doesn't apply: the schedule is the switch). Added to the deploy matrix like the preview
refresh lambda; the EventBridge rule and IAM role are created by the deploy workflow the same way.

## Audit

`health.host_added`, `health.host_removed` (org, actor, host), `link.failover_changed` (backups count,
unavailable page) — in the organization's audit log. State changes made by the checker are not audited
(they are events and alerts, not actions).

## Deferred

- Uptime history and response-time charts (only the last result is stored).
- Soft-404 and parked-domain detection (a 200 page that says "not found", a domain-parking page).
- Content checks (a keyword must appear), custom check paths per host, regional probes.
- Very large scale: batching url checks per host into one connection, sharding the reconciler, moving
  `health_link` maintenance to triggers.
- Checking links behind a router or a landing page (their targets are many or none).
- The reconcile is platform-wide (cheap now: a handful of set-based statements); at a large scale it should
  reconcile only the touched organizations' hosts.
- Per-link check history on the link details (only the current state, last status and last check show).

## Open questions

1. **Referral value limit.** The +1 host per paying friend is worth 1.11 % of a $9 payment at the seeded price
   (10 hosts for $1); to keep the default formula valid the default `referral.max_value_percent` went from 35
   to 37. Alternatives: price hosts lower, give 1 host per 2 friends, or make room elsewhere.
2. All numbers: quotas (0/3/10/50), intervals (60/15/5/1 min), composable prices, thresholds (share 3,
   house 5, house interval 60 min, url factor 4, cap 20 per host, 3 failures / 2 successes).
3. Should Free organizations get 1 monitored host (a taste), instead of 0 + earn by referral?
4. Should a gift also be offered below the share threshold when the sponsor opts in ("share my monitoring")?
5. Should `unverifiable` (401/403/429) ever trigger failover, e.g. per link opt-in for sites behind a login
   wall we know about?
6. Hosts are compared without the port and without folding `www.`; should `www.example.com` and
   `example.com` be one host for the quota?
7. Who may take and give back slots: now any member takes one (within the quota) and admins or the member who
   added it give it back; the bonus-slot and monitoring-stopped inbox items go to members accordingly. Should
   taking a slot be admin-only?
