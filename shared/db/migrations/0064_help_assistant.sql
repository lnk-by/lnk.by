-- 0064_help_assistant: the AI assistant "Ask lnk.by" (docs/HELP_ASSISTANT.md).
--
-- 1. entitlement.assistant_questions_monthly: questions an organization may ask the assistant per calendar
--    month (UTC); 0 = not available, -1 = unlimited. Free and Starter 0, Pro 200, Enterprise 2000. Only seed
--    rows that have no value yet are set, so a value a superadmin chose stays.
-- 2. Composable in "Build your own plan": options 0 / 200 / 1000 / 2000 / unlimited, priced so one question
--    is worth at most 0.5¢ (conservatively above its model cost; docs/HELP_ASSISTANT.md, "Costs").
-- 3. assistant_usage: the count of questions per organization and month — no questions or answers stored.
-- 4. The Referral bonus earns it: +50 questions a month for every 10 paying friends (perReferrals +
--    perReferralUnits), ceiling 50. Worth 0.28 % of a $9 payment, so the default formula is 34.93 % (limit
--    35 %). Only the untouched 0059 seed (updated_by IS NULL) is replaced; an edited formula stays — a
--    superadmin can add the step in the Referral bonus editor.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0064_help_assistant.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS assistant_questions_monthly INT;  -- NULL = inherit; -1 = unlimited
UPDATE entitlement SET assistant_questions_monthly = 0    WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0', 'def:org:1', 'def:usr:1') AND assistant_questions_monthly IS NULL;
UPDATE entitlement SET assistant_questions_monthly = 200  WHERE id IN ('def:org:2', 'def:usr:2') AND assistant_questions_monthly IS NULL;
UPDATE entitlement SET assistant_questions_monthly = 2000 WHERE id IN ('def:org:3', 'def:usr:3') AND assistant_questions_monthly IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('assistant_questions_monthly', '0', NULL, 0), ('assistant_questions_monthly', '200', NULL, 1), ('assistant_questions_monthly', '1000', NULL, 2),
	('assistant_questions_monthly', '2000', NULL, 3), ('assistant_questions_monthly', '-1', 'Unlimited', 4)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('assistant_questions_monthly', '0', 'USD', 0), ('assistant_questions_monthly', '200', 'USD', 100), ('assistant_questions_monthly', '1000', 'USD', 400),
	('assistant_questions_monthly', '2000', 'USD', 700), ('assistant_questions_monthly', '-1', 'USD', 1500)
ON CONFLICT (feature, value, currency) DO NOTHING;

CREATE TABLE IF NOT EXISTS assistant_usage (
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	month           DATE NOT NULL,              -- the first day of the month, UTC
	questions       INT  NOT NULL DEFAULT 0 CHECK (questions >= 0),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (organization_id, month)
);

UPDATE referral_config SET config = '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
	"perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10, "assistant_questions_monthly": 10},
	"perReferralUnits": {"assistant_questions_monthly": 50},
	"stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
	            "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
	            "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5, "assistant_questions_monthly": 50}
}'::jsonb, updated_at = now()
WHERE id = 'default' AND updated_by IS NULL AND config = '{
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
