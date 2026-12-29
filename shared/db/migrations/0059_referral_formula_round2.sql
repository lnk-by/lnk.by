-- 0059_referral_formula_round2: every limited capability earnable, and the step bonus (docs/REFERRALS.md,
-- "Default numbers and their value", "Per-referral steps", "The step bonus").
--
-- 1. entitlement_grant.source_kind gains 'referral_step' (+1 API token / brand protection / seat for every
--    N active referrals) and 'referral_boost' (the step bonus: +25 % on the rate-based bonus for every 10
--    active referrals), one row per organization, feature and kind.
-- 2. The default formula: password links and branded QR at 10 active friends, +1 API token, brand
--    protection and seat per 10, the step bonus (every 10: +25 %), landing pages 0.3 per $1 (was 0.5) to
--    make room, ceilings above the boosted maximum. Worth 34.65 % of the payment in USD with the seeded
--    feature prices, under the new default limit referral.max_value_percent = 35 (a Go default; a value a
--    superadmin saved stays).
--    Only a formula no superadmin ever saved (updated_by IS NULL) is replaced; an edited one is left alone.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0059_referral_formula_round2.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE entitlement_grant DROP CONSTRAINT IF EXISTS entitlement_grant_source_kind_check;
ALTER TABLE entitlement_grant ADD CONSTRAINT entitlement_grant_source_kind_check
	CHECK (source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'superadmin'));
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_org_kind ON entitlement_grant (org_id, feature, source_kind)
	WHERE source_kind IN ('referral_step', 'referral_boost');

UPDATE referral_config SET config = '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
	"perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10},
	"stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
	            "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
	            "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5}
}'::jsonb, updated_at = now()
WHERE id = 'default' AND updated_by IS NULL AND config <> '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
	"perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10},
	"stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
	            "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
	            "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5}
}'::jsonb;

COMMIT;
