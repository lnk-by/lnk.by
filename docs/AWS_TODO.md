# AWS to-do

Work the AWS deployment still needs: jobs that run in the standalone server (`server/main.go` loops) but
nothing schedules on AWS yet, and manual infrastructure steps. Add to this list whenever a feature ships a
periodic job or an infra requirement without the AWS part; remove an item once it is deployed.

## Periodic jobs not scheduled on AWS

| Job | Runs locally | On AWS it needs | Source |
|---|---|---|---|
| System alerts: `alerts.RunOnce` (router problems, limits, expiring links/tokens, billing) | `server` loop, `ALERTS_INTERVAL` (1h) | a lambda (or the notify drain lambda's handler) on an EventBridge `rate(1 hour)` rule, like `aws_notify_drain_schedule` | [INBOX.md](INBOX.md) |
| Referral job: `referral.RunDue` (holds, slots, grants; contest closing on feature/referral-contests) | `server` hourly loop; `POST /admin/referrals/run` by hand | a scheduled lambda on an EventBridge `rate(1 hour)` rule | [REFERRALS.md](REFERRALS.md), [REFERRAL_CONTESTS.md](REFERRAL_CONTESTS.md) |
| Requests maintenance: `requests.Maintain` (expire pending requests after 30 days, delete closed ones after a year) | `server` loop, `REQUESTS_INTERVAL` (1h) | a scheduled lambda on an EventBridge `rate(1 hour)` rule (could share the alerts lambda); until then a pending request past its expiry still can't be decided (checked at decision time) | [REQUESTS.md](REQUESTS.md) |

## Configuration and infrastructure

- Redirect lambda: set `APP_BASE_URL` (the visitor "link unavailable" page links to it).
- Brochure (PDF) lambda: memory and timeout; S3 CORS and a lifecycle rule for generated files ([BROCHURE.md](BROCHURE.md)).
- Uploads: API Gateway / Lambda 6 MB request body cap vs the per-plan file limits ([UPLOADS.md](UPLOADS.md)).
- Secrets: move them from `.env` to SSM Parameter Store / Secrets Manager read through the lambda's IAM role, and stop
  logging secrets (pre-production).
- Email (SES): domain verification, SPF/DKIM/DMARC — needed before the inbox email digest ([INBOX.md](INBOX.md)).
