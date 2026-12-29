# Audit log

Who did what, when, from where, and what changed. One append-only table, written by the API itself,
readable by superadmins (everything) and by an organization's admins (their organization, within their
plan's window). Old months are archived to files (S3 or a directory) and dropped from the database.

Code: `shared/service/audit` (model, recording, queries, archive, job), `shared/httpapi/audit_*.go`
(middleware, explicit entries, sign-in events, the API), `server/cmd/audit-archive`, web
`components/AuditLog.tsx` + `routes/OrgAudit.tsx` / `routes/AdminAudit.tsx`. Schema: migration
`0044_audit_log.sql`.

## Model

`audit_log`, partitioned by month on `occurred_at` (partitions `audit_log_yYYYYmMM`, UTC bounds; primary
key `(occurred_at, id)`, ids are UUIDv7). One row per event:

| Column | Meaning |
|--------|---------|
| `occurred_at` | when (UTC in the API, CSV and archives) |
| `org_id`, `org_name` | the organization the event belongs to; NULL = platform-level (sign-ins, superadmin grants, the deletion of an organization). The name is a snapshot, so it survives renames and deletion |
| `actor_kind` | `user`, `api_token`, `support`, `system`, `anonymous` (below) |
| `actor_id`, `actor_email` | the user (snapshot of the email); for an API token, the token's owner |
| `token_id`, `token_name` | API token entries: which token (name snapshot; never the secret) |
| `actor_system` | system entries: the component (`billing`, `billing.renewal`, `urlrisk`, `audit`) |
| `action` | dotted code, `<object>.<verb>`: `link.updated`, `member.role_changed`, `auth.login.failed`, … |
| `object_type`, `object_id`, `object_label` | what was acted on; the label is a snapshot (a link's key, a campaign's name, a member's email) |
| `changes` | JSONB `{field: {before, after, note}}`: only the fields that changed (below) |
| `result`, `http_status` | `success` / `failure` (HTTP ≥ 400), and the status the caller got |
| `route` | the request's method and route template, e.g. `PUT /shorturls/:id` (automatic entries, and explicit entries recorded during a request; NULL for background jobs) |
| `client_ip`, `user_agent`, `request_id` | from the request; `request_id` is also the `X-Request-Id` response header (a caller's own well-formed `X-Request-Id` is kept), so a support ticket can quote it |

Indexes: org + time, actor + time, action prefix, object, IP, request id.

### Actors

- **user**: a signed-in person (session or dev login).
- **api_token**: a request made with an API token; the entry names the token *and* its owner.
- **support**: a platform superadmin acting inside an organization they are not a member of (a
  superadmin who *is* a member acts as a user). Superadmins see their identity; the organization's admins
  see "lnk.by support" with no email, id or IP, and can't search or sort support entries by actor or IP.
- **system**: a background job (renewals, URL-risk auto-blocks, the audit job).
- **anonymous**: added to the four kinds of the original plan, for events with no signed-in caller —
  failed sign-ins, password-reset and sign-in-code requests.

## What is recorded

Three layers, one entry per request:

1. **Explicit entries** for the actions that matter, with the readable before/after:
   organizations (create, rename, status, settings, limits, content moved, deletion), membership
   (invite, invite sent/canceled, join, role change, removal, member limits), superadmins (invite,
   grant, revoke), plans and billing (plan changes incl. the superadmin override, plan catalog edits,
   prices, billing settings, checkout, cancel/resume, renewals and failed renewals), system settings,
   API tokens (name only), links (create, update, delete, claim, move, page/router change), QR codes,
   pages, routers, campaigns, brand protections, URL moderation (allow/block), flagged URL attempts,
   automatic account blocks, user accounts (status, limits, plan).
   Most are produced generically from the `auditSpecs` table in `httpapi/audit_capture.go`: for a listed
   route the middleware reads the object through its own GET route (an internal "twin" request with
   the caller's credentials, not logged and not audited) before and after the handler and diffs the two.
   Changes that happen inside a transaction are recorded *in that transaction* with
   `audit.Record(ctx, tx, entry)`, so a rollback drops the entry too: organization deletion
   (`org.deleted`), plan changes by billing and renewals, renewal results. `audit.Log` is the
   non-transactional variant (errors are logged, never fail the request).
2. **Automatic entries** (`api.post`, `api.put`, `api.patch`, `api.delete`) for every other mutating
   request of a signed-in caller: route template, object id from the path, status — never the body.
   Skipped: public high-volume and non-changing routes (`/go/…`, form submit, page preview, billing
   quote, payment webhooks) and sign-in routes (recorded as `auth.*`). GETs are not recorded.
3. **Sign-in events** (`auth.*`): `auth.login` (method `password`, `code`, `dev`, `oauth:google` /
   `oauth:github` / `oauth:facebook`), `auth.login.failed` (reason: invalid credentials, unknown or
   blocked account, unverified email, OAuth state/exchange errors, …), `auth.login.throttled`,
   `auth.logout`, `auth.signup` / `auth.signup.failed`, `auth.email_verified` /
   `auth.email_verification.failed`, `auth.password_reset.requested` / `.completed` / `.failed` /
   `.throttled`, `auth.login_code.requested`, `auth.identity_linked` / `auth.identity_unlinked`,
   `auth.extension_token_created`. They are platform-level (superadmins only). A failure names the
   account only when the attempted email belongs to one; otherwise only a short SHA-256 of the
   normalized email is kept (`changes.emailSha256`), so typos and probing don't fill the log with
   strangers' addresses. The IP is always kept. With `AUTH_MODE=jwt` (Cognito) sign-in happens at the
   identity provider and is not seen here.

**No duplicates:** an explicit entry marks the request; the automatic entry is then skipped — unless the
request failed (status ≥ 400), in which case the automatic failure entry is written as well. Known,
intended pairs: a refused flagged URL (`link.flagged` plus the failed `api.post`), and choosing the free
plan at checkout (`plan.changed` from the billing transaction plus `subscription.checkout`).

Cost: the automatic entry is one INSERT after the handler. Measured locally: ~0.8 ms per mutating request
(200 × PUT vs 200 × GET of the same route: 6.5 ms vs 5.7 ms including curl). The redirect (`/go`) is
untouched.

### Redaction

`audit.Diff(before, after, opts…)` builds `changes` and never stores secrets:

- secret fields — `password`, `passwordHash`, `secret`, `token`, `accessToken`, `refreshToken`,
  `apiKey`, `authorization`, `cookie`, `session`, `privateKey`, `signature`, `code`, `otp`,
  `webhookSecret`, `credentials`, … (also as suffixes, e.g. `smtpPassword`) — become
  `{before: <was set>, after: <is set>, note: "redacted"}`;
- content fields — `headers`, `body`, `payload`, form `submissions` / `answers` — become
  `{note: "omitted"}` (they may hold personal data of third parties);
- noise (`createdAt`, `updatedAt`, `lastUsedAt`) is skipped; long strings are cut at 500 characters;
  large nested values are replaced by `"[large value]"`;
- route-specific options: a system setting marked secret stores no value, a page's `configuration` is
  omitted, invitation tokens appear only as `inv:<hash prefix>`.

`audit.Redact` / `audit.IsSecret` are the building blocks; `TestRedaction` covers them.

## Append-only

A trigger on `audit_log` refuses UPDATE and DELETE (`insufficient_privilege`). The only exceptions are
two `SECURITY DEFINER` functions that set a transaction-local flag (`audit.privileged`):

- `audit_purge_org(org UUID)` — deletes a deleted organization's entries (after the grace period);
- `audit_anonymize_user(uid UUID, label TEXT)` — replaces a deleted user's email snapshot (only the
  `actor_email` and `object_label` columns may change).

The archive job's `DROP TABLE` of a whole month partition is the only other removal. `TRUNCATE` is not
caught by row triggers (the test helpers rely on it); in production revoke it from the application role:

```sql
REVOKE UPDATE, DELETE, TRUNCATE ON audit_log FROM lnkby_app;
```

(the functions run as their owner, so purge/anonymize keep working).

## API

| Route | Who |
|-------|-----|
| `GET /audit` | superadmins: every entry; `org` filters by organization id or name |
| `GET /organizations/:id/audit` | the organization's admins (members: 403), within the plan window; superadmins: everything |
| `GET /audit/archives` | superadmins: archived files (`?org=` for one organization's), and whether an archive is configured |
| `GET /audit/archives/:id/download` | superadmins: the file, streamed from the store, `X-Checksum-Sha256` header |

Filters (every column): `from` / `to` (RFC 3339, or `YYYY-MM-DD` — a `to` date is inclusive), `actor`
(email / token name / component substring, or a user id), `actorKind`, `action` (prefix: `member.`),
`objectType`, `objectId`, `object` (label substring), `result`, `ip` (address or CIDR), `requestId`,
`org`. Sorting: `sort` = `occurredAt` (default), `org`, `actor`, `actorKind`, `action`, `objectType`,
`objectId`, `objectLabel`, `result`, `httpStatus`, `clientIp`; `order` = `desc` (default) / `asc`.

Paging: `limit` up to 500 (default 100). Time order pages by keyset — `nextCursor` → `cursor` — and is
cheap at any depth. Other orders page by `offset` (`nextOffset`), capped at 10,000 entries deep: narrow
the filter (a date range) to go further. `format=csv` streams the whole filtered result (no cap) as CSV;
cells that would start a spreadsheet formula are prefixed with `'`. Exports and archive downloads are
themselves recorded (`audit.exported`, `audit.archive_downloaded`).

### Plan window

The entitlement `audit_days`: Free 0 (no audit view: 403), Starter 30, Pro 365, Enterprise -1
(unlimited); composable in custom plans (0 / 30 / 365 / unlimited). It limits what an organization's
admins *see*; entries are kept regardless of plan (retention below), so upgrading shows the history.
The answer carries `windowDays`.

## Retention and archive

The job (`audit.RunJob`) runs in the server every `AUDIT_JOB_INTERVAL` (default `24h`; `off` disables
it), or once via `cd server && go run ./cmd/audit-archive` (cron / a scheduled task; exits non-zero on
failure). On AWS the lambda `aws/audit/job` runs it once per invocation on an EventBridge `rate(1 day)`
schedule (deploy it with "📜 Audit-log job lambda" in Manage Application). There `AUDIT_ARCHIVE` is a GitHub
environment variable, meant for a private bucket (the deployment's `S3_BUCKET` is publicly readable). The
deploy passes it to the job and to the API lambda (which serves the archived files to the superadmin) and
grants the job's role GetObject/PutObject and the API's GetObject on its prefix (docs/AWS_IAM.md). Each run, idempotently:

1. creates the current and the next 2 months' partitions (entries also create theirs on demand);
2. purges deleted organizations' entries after `AUDIT_DELETED_ORG_DAYS` (default 90);
3. anonymizes deleted users after `AUDIT_DELETED_USER_DAYS` (default 90);
4. archives every month older than `AUDIT_RETENTION_MONTHS` (default 13, so a full year back is always
   in the database), then drops its partition.

| Variable | Default | |
|----------|---------|---|
| `AUDIT_RETENTION_MONTHS` | 13 | months kept in the database |
| `AUDIT_ARCHIVE` | unset | `s3://bucket/prefix/` or `file:///absolute/path/`. **Unset: nothing is archived and nothing is dropped** (a warning is logged) |
| `AUDIT_JOB_INTERVAL` | 24h | server timer; `off` / `0` |
| `AUDIT_DELETED_ORG_DAYS` | 90 | grace before a deleted organization's entries are purged |
| `AUDIT_DELETED_USER_DAYS` | 90 | grace before a deleted user's email is replaced |

### Archive format and verification

Per month: `YYYY/MM/platform.jsonl.gz` (every entry of the month) and `YYYY/MM/org-<uuid>.jsonl.gz` (one
per organization, so an organization's history can be handed over on its own). Gzip JSON Lines, one
entry per line in the API's JSON shape, ordered by time.

A month is dropped only when all of this holds, in order: every file is written to a temporary file while
its SHA-256 and line count are computed; uploaded; **read back from the store** and its hash and line
count compared; then, in one transaction, the partition is locked, its row count compared once more with
the files, the files are recorded in `audit_archive` (month, organization, location, entries, sha256,
bytes) and the partition is dropped. Any failure keeps the partition and the next run retries the whole
month (files are overwritten; `audit_archive` rows are upserted), so the job is safe to re-run.

### An organization's own archive

`GET /organizations/:id/audit/archives` lists the organization's own files (never the platform file) for its
admins, and `…/archives/:file/download` serves one. Both follow the plan window: a month shows only when it
ends inside `audit_days` (archived months are older than the retention, so in practice an unlimited
window). An admin gets a re-encoded copy with support staff masked (as in the log view), so it has no
recorded checksum; a superadmin through the same route gets the stored file with `X-Checksum-Sha256`. The
Audit log page shows the card only when there are files. Downloads are recorded
(`audit.archive_downloaded`, with the organization).

### S3 setup

The server uses its usual AWS credentials (role / environment). It needs on the prefix:
`s3:PutObject`, `s3:GetObject` (the read-back and downloads). It never deletes.

Recommended: a dedicated bucket with versioning and **Object Lock** (compliance or governance mode), so
archived months can't be altered or deleted before the retention ends, and a lifecycle rule moving them
to cheaper storage. Keep archives for 7 years (a common requirement for financial / security records;
check what applies to you).

Object Lock default retention (set when creating the bucket with Object Lock enabled):

```json
{
  "ObjectLockEnabled": "Enabled",
  "Rule": {
    "DefaultRetention": { "Mode": "COMPLIANCE", "Years": 7 }
  }
}
```

Lifecycle (Glacier Instant Retrieval after 90 days, expiry after 7 years + a margin):

```json
{
  "Rules": [
    {
      "ID": "audit-archive",
      "Filter": { "Prefix": "audit/" },
      "Status": "Enabled",
      "Transitions": [ { "Days": 90, "StorageClass": "GLACIER_IR" } ],
      "Expiration": { "Days": 2600 },
      "NoncurrentVersionExpiration": { "NoncurrentDays": 30 }
    }
  ]
}
```

IAM policy for the server's role:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:GetObject"],
      "Resource": "arn:aws:s3:::lnkby-audit-archive/audit/*"
    }
  ]
}
```

with `AUDIT_ARCHIVE=s3://lnkby-audit-archive/audit/`. (Glacier Instant Retrieval keeps downloads from
the superadmin page working; deeper classes would need a restore first.)

## Deleted organizations and users

- **Organization deleted** (`DeleteCascade`): a platform-level `org.deleted` entry (name, plan, members
  re-homed) is written in the deletion transaction; the organization's own entries are *kept*, still
  under its id and name snapshot, so a superadmin can see what happened before. After
  `AUDIT_DELETED_ORG_DAYS` the job removes them (`audit_purge_org`) unless the organization exists again;
  the `org.deleted` entry itself stays.
- **User deleted**: after `AUDIT_DELETED_USER_DAYS` their email snapshot becomes
  `deleted user #<first 8 hex of the id>` (`audit_anonymize_user`), as actor and as object. What they
  did stays attributable to the same pseudonymous id.
- Archives are immutable by design: months already archived keep the original data. Answer erasure
  requests for archived months by deleting the affected files where the law requires it (Object Lock in
  governance mode allows a privileged delete; compliance mode does not — choose accordingly).

## API usage analytics

Counts over the log, shaped like the click analytics (docs/ANALYTICS.md): how the API is used, by whom,
on which routes, and how often it fails. Code: `shared/service/audit/stats.go`, `httpapi/audit_api.go`
(`auditStatsView`), web `components/ApiUsage.tsx` (the "API usage" switch on the audit pages,
`components/AuditTabs.tsx`), `lib/apiUsage.ts`.
Analytics links to it (an "API usage" button next to Flows) for whoever may open it: a superadmin (the
platform view in "All organizations" scope), or an admin of the active organization whose plan has an audit
view (`auditDays` ≠ 0); `lib/useStatsAccess.ts` (`apiUsage`, asked for by Analytics only).
Back the other way, the API usage view has "Link clicks → Analytics" (the platform view opens Analytics in
"All organizations" scope through `/analytics?scope=all`, which only a superadmin keeps).

**What it counts: writes, not reads.** Exactly what the log records — mutating requests (POST, PUT, PATCH,
DELETE) of signed-in callers (people in the app, API tokens, support), sign-in events (`auth.*`, incl.
refused ones) and background jobs (`system`). GET requests are not in the log, so a script that only reads
links or statistics shows nothing here. The page says so.

| Route | Who |
|-------|-----|
| `GET /audit/stats` | superadmins: the whole platform, or one organization with `?org=<id>` |
| `GET /organizations/:id/audit/stats` | the organization's admins, within the plan window (below); superadmins: everything |

Scoping is the log's, through the same code (`auditWindow`): members and other organizations' admins get
403, a plan with `auditDays` 0 gets 403, an admin counts only the last `auditDays` days (the answer carries
`windowDays`, and `windowFrom` when the window cut the range — the comparison period too, and a comparison
period wholly before the window is left out), and support staff are masked: they show as actor
`(support)`, without user agent, and can't be filtered for by email.

Parameters (as `/stats/summary`): `from`, `to` (local dates, inclusive; default the last 30 days), `tz`,
`filter=dim:value` (repeated; dimensions ANDed, values of one ORed; the value is everything after the first
colon, so route templates work), `series=<dim>` (+ `seriesTop`, default 5, at most 10) for one breakdown
over time, `compare=previous` for the previous period of the same length.

Dimensions:

| Dim | Value |
|-----|-------|
| `kind` | actor kind: `user`, `api_token`, `support`, `system`, `anonymous` |
| `token` | the API token's name (snapshot) |
| `actor` | the email (a token's calls also count for its owner) or the system component |
| `client` | the user agent's family: a script or HTTP library (`curl`, `python`, `go`, `node`, `postman`, `java`, …) or a browser (`chrome`, `edge`, `firefox`, `safari`, `opera`), else `other`. A whitelisted SQL `CASE` over the raw user agent (the click statistics parse theirs in Go at write time; here the raw string is stored, and SQL keeps filters and series in one query) |
| `route`, `method` | the route template, and its method |
| `action`, `object` | the action code and the object type |
| `result`, `status`, `statusClass` | success / failure, the exact HTTP status and its class (`2xx` …). Explicit entries of successful requests are written before the response, so they have no status: the status breakdowns cover failures and automatic entries |
| `org` | the organization's name (`(platform)` for platform-level entries); the platform view only |

Answer: `totals` (`calls`, `failures`, `actors` — distinct users and system components —, `tokens`) and
`previous` (its totals and breakdowns), `byDay` / `failuresByDay`, `byHourDate` / `failuresByHourDate`
(local date → 24 hours; the charts and the weekday × hour heatmap), `dims` (top 100 values per dimension
+ `(other)`) and `dimFailures`, and `series`. Country is not a dimension: the log keeps the IP, and a geo
lookup per distinct IP isn't worth it at this volume (add it if asked).

Cost: the queries (totals and series with `GROUPING SETS`, all breakdowns in one `LATERAL VALUES` scan,
the series, the previous period) are pipelined in one round trip. Each is bounded by `occurred_at` (only
the range's month partitions are read) and, in an organization's view, by `org_id` (the `(org_id,
occurred_at)` index). No new index: audit volume is small (writes only).

**Reads (not built).** Counting every call, GETs included, would not go through this log: it is a
compliance log with retention and archiving, and one row per read would multiply its size for no audit
value. It would take a separate lightweight counter — per organization, token, route, status class and
hour, summed in memory and upserted every minute or so (not a row per call), kept a few months.
It matters once API tokens are used for read-heavy integrations (dashboards, sync jobs) and customers ask
"how many calls did my token make" or for rate-limit visibility — roughly when there are paying API
customers or token traffic in the thousands of calls per day. Until then the write counts here answer the
usual questions (which integration changes what, and how often it fails).

## Privacy

The log holds personal data (emails, IPs, user agents) for security and accountability (a legitimate
interest under GDPR art. 6(1)(f)); it holds no passwords, tokens or form contents. Organization admins see
only their organization's entries, without support staff identities. Unknown emails of failed sign-ins
are stored only hashed.

## Notifications

`audit.Record` also publishes an organization's team, access and plan changes as `org.activity`
notification events (docs/NOTIFICATIONS.md), in the same statement batch, so an event exists only if its
entry does (inside a transaction: only if the change commits). Nothing is written unless a subscription of
the organization listens to `org.activity`. Actions (`activityActions` in `shared/service/audit/notify.go`):
`member.*`, `api_token.*`, `org.status_changed`, `org.settings_changed`, `org.entitlements_changed`,
`org.content_moved`, `plan.changed`, `subscription.canceled`, `subscription.resumed`,
`subscription.renewal_failed`; failures too (`result: "failure"`). The event carries the action, result,
actor, object and changes (redacted as in the log), never the client IP or user agent. Platform entries
(no organization, e.g. `auth.*`, `superadmin.*`) are not published.

## Deferred

- **Restoring an archived month** into the database for querying (today: download the files; they are
  JSON Lines, so `zcat | jq` or loading them into a scratch table works).
- **Tamper evidence**: a hash chain (each entry carries the hash of the previous one, per month) or
  signed monthly manifests, on top of append-only + Object Lock.
- **Notifications of platform actions** (sign-in failures, superadmin grants): subscriptions belong to an
  organization, so these need a platform-level destination (superadmins' inbox or email) first.
