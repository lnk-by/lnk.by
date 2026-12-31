# AWS to-do

Work the AWS deployment still needs: jobs that run in the standalone server (`server/main.go` loops) but
nothing schedules on AWS yet, and manual infrastructure steps. Add to this list whenever a feature ships a
periodic job or an infra requirement without the AWS part; remove an item once it is deployed.

## Periodic jobs not scheduled on AWS

| Job | Runs locally | On AWS it needs | Source |
|---|---|---|---|
| System alerts: `alerts.RunOnce` (router problems, limits, expiring links/tokens, billing) | `server` loop, `ALERTS_INTERVAL` (15m), plus the instant per-organization re-check after an action (`alerts.Touch`, server only) | a lambda (or the notify drain lambda's handler) on an EventBridge `rate(15 minutes)` rule, like `aws_notify_drain_schedule`. The instant re-check is off on Lambda (no handler registered: a goroutine doesn't survive the response), so action-caused alerts appear at the next scheduled run; if that is too slow, publish an `org.changed` message (SQS) from `orgchange` and let a small consumer call `alerts.RunOrg`, debounced by the queue's delay | [INBOX.md](INBOX.md) |
| Referral job: `referral.RunDue` (holds, slots, grants; contest closing on feature/referral-contests) | `server` hourly loop; `POST /admin/referrals/run` by hand | a scheduled lambda on an EventBridge `rate(1 hour)` rule | [REFERRALS.md](REFERRALS.md), [REFERRAL_CONTESTS.md](REFERRAL_CONTESTS.md) |
| Requests maintenance: `requests.Maintain` (expire pending requests after 30 days, delete closed ones after a year) | `server` loop, `REQUESTS_INTERVAL` (1h) | a scheduled lambda on an EventBridge `rate(1 hour)` rule (could share the alerts lambda); until then a pending request past its expiry still can't be decided (checked at decision time) | [REQUESTS.md](REQUESTS.md) |

## Configuration and infrastructure

- Redirect lambda: set `APP_BASE_URL` (the visitor "link unavailable" page links to it).
- Brochure (PDF) lambda: memory and timeout; S3 CORS and a lifecycle rule for generated files ([BROCHURE.md](BROCHURE.md)).
- Uploads: API Gateway / Lambda 6 MB request body cap vs the per-plan file limits ([UPLOADS.md](UPLOADS.md)).
- Secrets: move them from `.env` to SSM Parameter Store / Secrets Manager read through the lambda's IAM role, and stop
  logging secrets (pre-production).
- Payment providers ([BILLING.md](BILLING.md), "Payment providers", "Paddle"): set on the API lambda `PAYMENT_PROVIDER`,
  `BILLING_LIVE=true` (production), `API_BASE_URL` (the API's public origin, used for provider webhook URLs) and, for
  Paddle, `PADDLE_API_KEY`, `PADDLE_WEBHOOK_SECRET`, `PADDLE_CLIENT_TOKEN`, `PADDLE_ENVIRONMENT` (optional
  `PADDLE_TAX_MODE`, `PADDLE_TAX_CATEGORY`), and the `PAYPAL_*`, `CARDCOM_*`, `TRANZILA_*` variables of the providers in use
  ([payments/PAYPAL.md](payments/PAYPAL.md), [payments/ISRAEL.md](payments/ISRAEL.md)) — secrets from SSM/Secrets Manager. The webhook route
  `POST /billing/webhook/{provider}` must reach the API lambda without auth (API Gateway: no authorizer on it) with
  the **raw body** unchanged (signatures are over the exact bytes; no body mapping templates, no base64 surprises),
  and the `Paddle-Signature` header passed through. The API lambda timeout must cover the 25 s webhook deadline.
  The renewal loop (renewals, abandoned-checkout expiry) still has no scheduled lambda (see the renewal note in
  BILLING.md) — add one on an EventBridge `rate(1 hour)` rule.
- Email (SES): domain verification, SPF/DKIM/DMARC — needed before the inbox email digest ([INBOX.md](INBOX.md)).
