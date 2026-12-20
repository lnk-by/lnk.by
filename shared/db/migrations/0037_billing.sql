-- 0037_billing: billing foundations (docs/BILLING.md, phase 2) — prices per currency, feature options and
-- prices, subscriptions with the locked price, payments, and the fake payment provider's dev switch.
--
--   psql "$DB_URL" -f shared/db/migrations/0037_billing.sql
--
-- plan.price_cents / plan.currency are copied into plan_price (USD) and kept for now; a later migration
-- drops them. Safe to re-run.

BEGIN;

-- Plan prices: one row per plan and currency, set by hand (never converted). annual_minor NULL =
-- monthly × 12 less the annual discount (system setting billing.annual_discount_percent).
CREATE TABLE IF NOT EXISTS plan_price (
	plan          INT        NOT NULL REFERENCES plan ON DELETE CASCADE,
	currency      VARCHAR(3) NOT NULL,
	monthly_minor INT        NOT NULL CHECK (monthly_minor >= 0),
	annual_minor  INT                 CHECK (annual_minor >= 0),
	PRIMARY KEY (plan, currency)
);

-- Feature prices: the sellable values (options) of a capability and each option's monthly price per
-- currency. A composed plan costs the sum of its options. Every composable feature has a free option
-- equal to the root value, so an empty composition costs 0.
CREATE TABLE IF NOT EXISTS feature_option (
	feature VARCHAR(64)  NOT NULL,   -- entitlement column, e.g. 'max_short_urls'
	value   VARCHAR(128) NOT NULL,   -- the capability value as text: '500', '-1', 'true', '30d,90d,365d,never'
	label   VARCHAR(64),             -- optional display text, e.g. 'Unlimited'
	sort    INT NOT NULL DEFAULT 0,
	PRIMARY KEY (feature, value)
);

CREATE TABLE IF NOT EXISTS feature_price (
	feature      VARCHAR(64)  NOT NULL,
	value        VARCHAR(128) NOT NULL,
	currency     VARCHAR(3)   NOT NULL,
	amount_minor INT          NOT NULL CHECK (amount_minor >= 0),  -- monthly price of this option
	PRIMARY KEY (feature, value, currency),
	FOREIGN KEY (feature, value) REFERENCES feature_option ON DELETE CASCADE
);

-- An organization's subscription: its plan, currency, period, the locked price (quote) and renewal date.
-- organization.plan stays the pointer entitlements read; billing writes it.
CREATE TABLE IF NOT EXISTS subscription (
	id             UUID PRIMARY KEY,
	org_id         UUID NOT NULL UNIQUE REFERENCES organization ON DELETE CASCADE,
	plan           INT  NOT NULL REFERENCES plan,
	currency       VARCHAR(3)  NOT NULL,
	period         VARCHAR(5)  NOT NULL CHECK (period IN ('month', 'year')),
	status         VARCHAR(10) NOT NULL CHECK (status IN ('trialing', 'active', 'past_due', 'canceled')),
	quote          JSONB NOT NULL,          -- the locked price: list, discount lines, final amount
	period_start   TIMESTAMPTZ NOT NULL,
	period_end     TIMESTAMPTZ NOT NULL,    -- renewal date
	trial_plan     INT REFERENCES plan,     -- (phase 4) while trialing: the plan granted
	trial_end      TIMESTAMPTZ,
	pending_plan   INT REFERENCES plan ON DELETE SET NULL,  -- a downgrade waiting for period_end
	pending_period VARCHAR(5) CHECK (pending_period IN ('month', 'year')),
	provider       VARCHAR(16) NOT NULL,    -- 'fake', later a real one
	provider_ref   VARCHAR(128),            -- the provider's customer / payment-method reference
	cancel_at_end  BOOLEAN NOT NULL DEFAULT false,
	retry_count    INT NOT NULL DEFAULT 0,  -- failed renewal attempts in a row (past_due)
	next_retry_at  TIMESTAMPTZ,             -- past_due: when the renewal is tried again
	created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_subscription_due ON subscription (period_end) WHERE status IN ('active', 'past_due');

CREATE TABLE IF NOT EXISTS payment (
	id              UUID PRIMARY KEY,
	org_id          UUID NOT NULL REFERENCES organization ON DELETE CASCADE,
	subscription    UUID REFERENCES subscription ON DELETE SET NULL,
	kind            VARCHAR(10) NOT NULL CHECK (kind IN ('initial', 'renewal', 'proration', 'refund')),
	amount_minor    INT NOT NULL,
	currency        VARCHAR(3) NOT NULL,
	quote           JSONB NOT NULL,          -- what this payment buys (plan, period, lines)
	status          VARCHAR(10) NOT NULL CHECK (status IN ('pending', 'succeeded', 'failed')),
	provider        VARCHAR(16) NOT NULL,
	provider_ref    VARCHAR(128),
	idempotency_key VARCHAR(128) UNIQUE,     -- renewals: subscription + period, so a retry never charges twice
	message         TEXT,                    -- failure reason from the provider
	created_by      UUID REFERENCES customer(id) ON DELETE SET NULL,
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payment_org ON payment (org_id, created_at DESC);

-- Development only: organizations whose renewals the fake payment provider declines.
CREATE TABLE IF NOT EXISTS billing_fake_decline (
	org_id UUID PRIMARY KEY REFERENCES organization ON DELETE CASCADE
);

DROP TRIGGER IF EXISTS set_updated_at_subscription_trigger ON subscription;
CREATE TRIGGER set_updated_at_subscription_trigger BEFORE UPDATE ON subscription FOR EACH ROW EXECUTE FUNCTION set_updated_at();
DROP TRIGGER IF EXISTS set_updated_at_payment_trigger ON payment;
CREATE TRIGGER set_updated_at_payment_trigger BEFORE UPDATE ON payment FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Today's prices become the USD price list.
INSERT INTO plan_price (plan, currency, monthly_minor)
SELECT plan, currency, price_cents FROM plan
ON CONFLICT (plan, currency) DO NOTHING;

-- Placeholder feature options and monthly USD prices (to be reviewed with pricing). The first option of
-- each feature is the free one and equals the root value.
INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_short_urls', '25', NULL, 0), ('max_short_urls', '500', NULL, 1), ('max_short_urls', '10000', NULL, 2), ('max_short_urls', '-1', 'Unlimited', 3),
	('custom_keys', 'false', NULL, 0), ('custom_keys', 'true', NULL, 1),
	('max_campaigns', '1', NULL, 0), ('max_campaigns', '10', NULL, 1), ('max_campaigns', '100', NULL, 2), ('max_campaigns', '-1', 'Unlimited', 3),
	('max_urls_per_campaign', '5', NULL, 0), ('max_urls_per_campaign', '100', NULL, 1), ('max_urls_per_campaign', '1000', NULL, 2), ('max_urls_per_campaign', '-1', 'Unlimited', 3),
	('max_ttl_seconds', '2592000', '30 days', 0), ('max_ttl_seconds', '31536000', '1 year', 1), ('max_ttl_seconds', '0', 'Unlimited', 2),
	('stats_level', '1', 'Total clicks', 0), ('stats_level', '2', 'Daily', 1), ('stats_level', '3', 'Hourly + geo', 2),
	('smart_routing', 'false', NULL, 0), ('smart_routing', 'true', NULL, 1),
	('max_seats', '2', NULL, 0), ('max_seats', '5', NULL, 1), ('max_seats', '25', NULL, 2), ('max_seats', '-1', 'Unlimited', 3),
	('max_landing_pages', '3', NULL, 0), ('max_landing_pages', '25', NULL, 1), ('max_landing_pages', '250', NULL, 2), ('max_landing_pages', '-1', 'Unlimited', 3),
	('max_routers', '1', NULL, 0), ('max_routers', '10', NULL, 1), ('max_routers', '100', NULL, 2), ('max_routers', '-1', 'Unlimited', 3),
	('max_brand_protections', '0', NULL, 0), ('max_brand_protections', '3', NULL, 1), ('max_brand_protections', '25', NULL, 2), ('max_brand_protections', '-1', 'Unlimited', 3),
	('custom_qr', 'false', NULL, 0), ('custom_qr', 'true', NULL, 1),
	('form_relay', 'false', NULL, 0), ('form_relay', 'true', NULL, 1),
	('brand_protection', 'false', NULL, 0), ('brand_protection', 'true', NULL, 1),
	('max_qr_codes_per_link', '1', NULL, 0), ('max_qr_codes_per_link', '5', NULL, 1), ('max_qr_codes_per_link', '25', NULL, 2), ('max_qr_codes_per_link', '-1', 'Unlimited', 3),
	('stats_history_days', '30', NULL, 0), ('stats_history_days', '365', NULL, 1), ('stats_history_days', '730', NULL, 2), ('stats_history_days', '-1', 'Unlimited', 3),
	('custom_qr_refs', 'false', NULL, 0), ('custom_qr_refs', 'true', NULL, 1),
	('max_api_tokens', '0', NULL, 0), ('max_api_tokens', '2', NULL, 1), ('max_api_tokens', '10', NULL, 2), ('max_api_tokens', '-1', 'Unlimited', 3),
	('api_token_ttls', '30d,90d,365d', NULL, 0), ('api_token_ttls', '30d,90d,365d,never', NULL, 1),
	('qr_stats', 'false', NULL, 0), ('qr_stats', 'true', NULL, 1)
ON CONFLICT (feature, value) DO NOTHING;

INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_short_urls', '25', 'USD', 0), ('max_short_urls', '500', 'USD', 300), ('max_short_urls', '10000', 'USD', 1200), ('max_short_urls', '-1', 'USD', 4000),
	('custom_keys', 'false', 'USD', 0), ('custom_keys', 'true', 'USD', 200),
	('max_campaigns', '1', 'USD', 0), ('max_campaigns', '10', 'USD', 100), ('max_campaigns', '100', 'USD', 300), ('max_campaigns', '-1', 'USD', 800),
	('max_urls_per_campaign', '5', 'USD', 0), ('max_urls_per_campaign', '100', 'USD', 100), ('max_urls_per_campaign', '1000', 'USD', 200), ('max_urls_per_campaign', '-1', 'USD', 500),
	('max_ttl_seconds', '2592000', 'USD', 0), ('max_ttl_seconds', '31536000', 'USD', 100), ('max_ttl_seconds', '0', 'USD', 300),
	('stats_level', '1', 'USD', 0), ('stats_level', '2', 'USD', 200), ('stats_level', '3', 'USD', 500),
	('smart_routing', 'false', 'USD', 0), ('smart_routing', 'true', 'USD', 300),
	('max_seats', '2', 'USD', 0), ('max_seats', '5', 'USD', 300), ('max_seats', '25', 'USD', 1200), ('max_seats', '-1', 'USD', 3000),
	('max_landing_pages', '3', 'USD', 0), ('max_landing_pages', '25', 'USD', 200), ('max_landing_pages', '250', 'USD', 600), ('max_landing_pages', '-1', 'USD', 1500),
	('max_routers', '1', 'USD', 0), ('max_routers', '10', 'USD', 200), ('max_routers', '100', 'USD', 500), ('max_routers', '-1', 'USD', 1200),
	('max_brand_protections', '0', 'USD', 0), ('max_brand_protections', '3', 'USD', 300), ('max_brand_protections', '25', 'USD', 1000), ('max_brand_protections', '-1', 'USD', 2500),
	('custom_qr', 'false', 'USD', 0), ('custom_qr', 'true', 'USD', 200),
	('form_relay', 'false', 'USD', 0), ('form_relay', 'true', 'USD', 200),
	('brand_protection', 'false', 'USD', 0), ('brand_protection', 'true', 'USD', 500),
	('max_qr_codes_per_link', '1', 'USD', 0), ('max_qr_codes_per_link', '5', 'USD', 100), ('max_qr_codes_per_link', '25', 'USD', 300), ('max_qr_codes_per_link', '-1', 'USD', 600),
	('stats_history_days', '30', 'USD', 0), ('stats_history_days', '365', 'USD', 200), ('stats_history_days', '730', 'USD', 400), ('stats_history_days', '-1', 'USD', 1000),
	('custom_qr_refs', 'false', 'USD', 0), ('custom_qr_refs', 'true', 'USD', 100),
	('max_api_tokens', '0', 'USD', 0), ('max_api_tokens', '2', 'USD', 300), ('max_api_tokens', '10', 'USD', 800), ('max_api_tokens', '-1', 'USD', 2000),
	('api_token_ttls', '30d,90d,365d', 'USD', 0), ('api_token_ttls', '30d,90d,365d,never', 'USD', 200),
	('qr_stats', 'false', 'USD', 0), ('qr_stats', 'true', 'USD', 200)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;
