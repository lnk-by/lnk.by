-- 0057_referral_default_more: a richer default Referral bonus formula (docs/REFERRALS.md, "Default numbers
-- and their value"): besides short links, landing pages and campaigns, each paying friend now also adds
-- routers, notification subscriptions and upload storage, and 10 active friends turn on QR statistics.
-- Worth 24.80 % of the payment in USD with the seeded feature prices (limit: referral.max_value_percent, 25).
--
-- Only the untouched seed is replaced: the row must still hold the formula 0051 seeded and must never have
-- been saved by a superadmin (updated_by IS NULL). An edited formula is left alone.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0057_referral_default_more.sql
--
-- Safe to re-run (the second run matches nothing).

BEGIN;

UPDATE referral_config SET config = '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "qr_stats": 10},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100,
	            "max_routers": 50, "max_notification_subscriptions": 20, "storage_mb": 5000}
}'::jsonb, updated_at = now()
WHERE id = 'default' AND updated_by IS NULL AND config = '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100}
}'::jsonb;

COMMIT;
