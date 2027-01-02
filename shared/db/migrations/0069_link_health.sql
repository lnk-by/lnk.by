-- 0069_link_health: link health monitoring and failover (docs/LINK_HEALTH.md).
--
-- 1. Entitlements: max_monitored_hosts (Free 0, Starter 3, Pro 10, Enterprise 50; -1 = unlimited) and
--    health_check_minutes (the shortest check interval: root 60, Starter 15, Pro 5, Enterprise 1). Only seed
--    rows without a value are set, so a superadmin's choice stays. Both composable in "Build your own plan".
-- 2. shorturl.target_host (generated: the lower-cased host of the target) and shorturl.failover (what the
--    redirect does while the target is down: NULL = normal, '' = the "temporarily unavailable" page,
--    otherwise the backup URL; maintained by the checker, read by the redirect's single lookup).
-- 3. link_failover (per-link backups + unavailable-page switch), health_host_sub (an organization's monitored
--    hosts = slots), health_target (one row per checked host / URL for the whole platform), health_link (the
--    monitored links, derived), health_gift (organizations monitored for free by another one's slot).
-- 4. The Referral bonus earns +1 monitored host per paying friend (perReferrals), ceiling 10. Only the
--    untouched 0064 seed (updated_by IS NULL) is replaced.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0069_link_health.sql
--
-- Safe to re-run.

BEGIN;

-- 1. entitlements ----------------------------------------------------------------------------------------
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_monitored_hosts INT;   -- NULL = inherit; -1 = unlimited
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS health_check_minutes INT;  -- NULL = inherit; >= 1, lower = more often
UPDATE entitlement SET max_monitored_hosts = 0  WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND max_monitored_hosts IS NULL;
UPDATE entitlement SET max_monitored_hosts = 3  WHERE id IN ('def:org:1', 'def:usr:1') AND max_monitored_hosts IS NULL;
UPDATE entitlement SET max_monitored_hosts = 10 WHERE id IN ('def:org:2', 'def:usr:2') AND max_monitored_hosts IS NULL;
UPDATE entitlement SET max_monitored_hosts = 50 WHERE id IN ('def:org:3', 'def:usr:3') AND max_monitored_hosts IS NULL;
UPDATE entitlement SET health_check_minutes = 60 WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND health_check_minutes IS NULL;
UPDATE entitlement SET health_check_minutes = 15 WHERE id IN ('def:org:1', 'def:usr:1') AND health_check_minutes IS NULL;
UPDATE entitlement SET health_check_minutes = 5  WHERE id IN ('def:org:2', 'def:usr:2') AND health_check_minutes IS NULL;
UPDATE entitlement SET health_check_minutes = 1  WHERE id IN ('def:org:3', 'def:usr:3') AND health_check_minutes IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_monitored_hosts', '0', NULL, 0), ('max_monitored_hosts', '10', NULL, 1), ('max_monitored_hosts', '25', NULL, 2), ('max_monitored_hosts', '50', NULL, 3),
	('health_check_minutes', '60', 'Hourly', 0), ('health_check_minutes', '15', 'Every 15 minutes', 1), ('health_check_minutes', '5', 'Every 5 minutes', 2), ('health_check_minutes', '1', 'Every minute', 3)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_monitored_hosts', '0', 'USD', 0), ('max_monitored_hosts', '10', 'USD', 100), ('max_monitored_hosts', '25', 'USD', 200), ('max_monitored_hosts', '50', 'USD', 300),
	('health_check_minutes', '60', 'USD', 0), ('health_check_minutes', '15', 'USD', 100), ('health_check_minutes', '5', 'USD', 300), ('health_check_minutes', '1', 'USD', 800)
ON CONFLICT (feature, value, currency) DO NOTHING;

-- 2. shorturl columns --------------------------------------------------------------------------------------
-- The host of the target as the checker and the quota see it: lower case, no user info, no port, no trailing
-- dot. NULL for a target that isn't an absolute URL. Mirrors linkhealth.HostOf (a test keeps them in step).
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS target_host TEXT GENERATED ALWAYS AS
	(NULLIF(rtrim(lower(substring(target from '^[A-Za-z][A-Za-z0-9+.-]*://(?:[^@/?#]*@)?([^/?#:@\[\]]+)')), '.'), '')) STORED;
CREATE INDEX IF NOT EXISTS idx_shorturl_target_host ON shorturl (target_host) WHERE status = 'active';
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS failover TEXT;

-- 3. tables -------------------------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS link_failover (
	key              VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	backups          TEXT[]      NOT NULL DEFAULT '{}',     -- ordered backup URLs (at most 5)
	unavailable_page BOOLEAN     NOT NULL DEFAULT false,    -- no healthy backup: show the unavailable page
	updated_by       UUID,
	updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS health_host_sub (
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	created_by      UUID,
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	active          BOOLEAN     NOT NULL DEFAULT true,      -- false: over the organization's quota (a downgrade)
	PRIMARY KEY (organization_id, host)
);
CREATE INDEX IF NOT EXISTS idx_health_host_sub_host ON health_host_sub (host);

CREATE TABLE IF NOT EXISTS health_target (
	id               BIGSERIAL PRIMARY KEY,
	kind             VARCHAR(4)  NOT NULL CHECK (kind IN ('host', 'url')),
	host             TEXT        NOT NULL,
	url              TEXT        NOT NULL,                  -- host: its root URL; url: the URL checked
	interval_seconds INT         NOT NULL CHECK (interval_seconds > 0),
	next_check_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
	claimed_by       TEXT,
	claimed_at       TIMESTAMPTZ,
	state            VARCHAR(12) NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown', 'up', 'down', 'unverifiable')),
	cause            VARCHAR(12) NOT NULL DEFAULT '',       -- '' | unreachable | failing | gone | unverifiable
	last_status      INT         NOT NULL DEFAULT 0,        -- the final HTTP status, 0 = none
	last_error       TEXT        NOT NULL DEFAULT '',
	last_cause       VARCHAR(12) NOT NULL DEFAULT '',       -- the last check's cause, before confirmation
	last_checked_at  TIMESTAMPTZ,
	last_change_at   TIMESTAMPTZ,
	fails            INT         NOT NULL DEFAULT 0,        -- consecutive failures
	oks              INT         NOT NULL DEFAULT 0,        -- consecutive successes
	chain            JSONB       NOT NULL DEFAULT '[]',     -- the redirect chain of the last check
	elapsed_ms       INT         NOT NULL DEFAULT 0,
	on_house         BOOLEAN     NOT NULL DEFAULT false,    -- kept on by us after its sponsors left (popular host)
	created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE (kind, url)
);
CREATE INDEX IF NOT EXISTS idx_health_target_due ON health_target (next_check_at);
CREATE INDEX IF NOT EXISTS idx_health_target_host ON health_target (host);

CREATE TABLE IF NOT EXISTS health_link (
	key             VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	coverage        VARCHAR(5)  NOT NULL CHECK (coverage IN ('own', 'gift', 'house')),
	status          VARCHAR(12) NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'up', 'down', 'unverifiable')),
	cause           VARCHAR(12) NOT NULL DEFAULT '',        -- why it is down / unverifiable
	changed_at      TIMESTAMPTZ,                            -- the last status change
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_health_link_org ON health_link (organization_id);
CREATE INDEX IF NOT EXISTS idx_health_link_host ON health_link (host);

CREATE TABLE IF NOT EXISTS health_gift (
	organization_id UUID        NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	host            TEXT        NOT NULL,
	since           TIMESTAMPTZ NOT NULL DEFAULT now(),
	stopped_at      TIMESTAMPTZ,                            -- the gift ended (health.monitoring_stopped)
	PRIMARY KEY (organization_id, host)
);

-- 4. the Referral bonus: +1 monitored host per paying friend -------------------------------------------------
UPDATE referral_config SET config = '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
	                  "max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
	"perReferrals": {"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10, "assistant_questions_monthly": 10, "max_monitored_hosts": 1},
	"perReferralUnits": {"assistant_questions_monthly": 50},
	"stepBonus": {"every": 10, "percent": 25, "maxSteps": 0},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
	            "max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
	            "max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5, "assistant_questions_monthly": 50,
	            "max_monitored_hosts": 10}
}'::jsonb, updated_at = now()
WHERE id = 'default' AND updated_by IS NULL AND config = '{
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
}'::jsonb;

COMMIT;
