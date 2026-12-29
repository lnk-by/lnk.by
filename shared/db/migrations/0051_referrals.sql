-- 0051_referrals: the Referral bonus (docs/REFERRALS.md).
--
-- 1. email_normalize(text) + customer.email_norm (set by a trigger on every write, backfilled): compare
--    addresses the way mail providers do (john+1@gmail.com = j.o.h.n@googlemail.com = john@gmail.com).
--    The address is stored as typed; email_norm is only for comparisons. NOT unique.
-- 2. entitlement_grant: additive capacity on top of an organization's resolved entitlements
--    (referral bonuses, referral milestones and superadmin comps). Survives plan changes.
-- 3. referral: one invitation-to-payment record per invitee (invitee_id UNIQUE = one referral, ever).
-- 4. referral_link: a user's personal, multi-use referral code.
-- 5. referral_config: the single global bonus formula (rates per currency, caps, milestones, ceiling).
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0051_referrals.sql
--
-- Safe to re-run.

BEGIN;

-- 1. email normalization ------------------------------------------------------------------------------
-- Mirrored by shared/service/referral/emailnorm.go (a test asserts both agree):
--   trim + lowercase; googlemail.com -> gmail.com; drop everything from the first '+' in the local part
--   (every domain); drop dots in the local part for gmail.com only.
CREATE OR REPLACE FUNCTION email_normalize(e TEXT) RETURNS TEXT LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
	s   TEXT;
	at  INT;
	loc TEXT;
	dom TEXT;
BEGIN
	IF e IS NULL THEN
		RETURN NULL;
	END IF;
	s := lower(btrim(e));
	IF position('@' IN s) = 0 THEN
		RETURN s;
	END IF;
	at := length(s) - position('@' IN reverse(s)) + 1; -- the last '@'
	loc := substr(s, 1, at - 1);
	dom := substr(s, at + 1);
	IF dom = 'googlemail.com' THEN
		dom := 'gmail.com';
	END IF;
	IF position('+' IN loc) > 0 THEN
		loc := substr(loc, 1, position('+' IN loc) - 1);
	END IF;
	IF dom = 'gmail.com' THEN
		loc := replace(loc, '.', '');
	END IF;
	RETURN loc || '@' || dom;
END $$;

ALTER TABLE customer ADD COLUMN IF NOT EXISTS email_norm VARCHAR(255);

CREATE OR REPLACE FUNCTION customer_email_norm() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
	NEW.email_norm := email_normalize(NEW.email);
	RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS trg_customer_email_norm ON customer;
CREATE TRIGGER trg_customer_email_norm BEFORE INSERT OR UPDATE OF email ON customer
	FOR EACH ROW EXECUTE FUNCTION customer_email_norm();

UPDATE customer SET email_norm = email_normalize(email) WHERE email_norm IS DISTINCT FROM email_normalize(email);
CREATE INDEX IF NOT EXISTS idx_customer_email_norm ON customer (email_norm);

-- 2. additive grants ----------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS entitlement_grant (
	id          UUID PRIMARY KEY,
	org_id      UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	feature     VARCHAR(64) NOT NULL,     -- entitlement column: max_short_urls, custom_keys, …
	delta       INT,                      -- numeric capabilities: the added amount (> 0)
	flag        BOOLEAN,                  -- boolean capabilities: true = granted
	source_kind VARCHAR(20) NOT NULL CHECK (source_kind IN ('referral', 'referral_milestone', 'superadmin')),
	source_id   UUID,                     -- referral.id; NULL for milestones and superadmin grants
	status      VARCHAR(10) NOT NULL CHECK (status IN ('active', 'suspended', 'ended', 'revoked')),
	valid_until TIMESTAMPTZ,              -- NULL = while the source holds (superadmin grants may expire)
	note        TEXT,                     -- superadmin only, never shown to the customer
	created_by  UUID,
	created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	CHECK ((delta IS NULL) <> (flag IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_entitlement_grant_org ON entitlement_grant (org_id) WHERE status = 'active';
-- one grant row per referral and feature (recomputed in place), one milestone row per org and feature
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_referral ON entitlement_grant (source_id, feature) WHERE source_kind = 'referral';
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_milestone ON entitlement_grant (org_id, feature) WHERE source_kind = 'referral_milestone';

-- 3. referrals ----------------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS referral (
	id                 UUID PRIMARY KEY,
	referrer_id        UUID REFERENCES customer(id) ON DELETE SET NULL,      -- history survives
	bonus_org_id       UUID REFERENCES organization(id) ON DELETE SET NULL,
	source             VARCHAR(8) NOT NULL CHECK (source IN ('invite', 'link')),
	token              VARCHAR(32),               -- the platform invite (sealed_context) it came from
	invitee_email      VARCHAR(255),              -- as typed (invite) or as signed up (link)
	invitee_email_norm VARCHAR(255),
	invitee_id         UUID UNIQUE REFERENCES customer(id) ON DELETE SET NULL, -- one referral per invitee, ever
	status             VARCHAR(12) NOT NULL CHECK (status IN ('invited', 'signed_up', 'on_hold', 'active', 'waiting',
	                       'suspended', 'ended', 'not_eligible', 'revoked', 'expired', 'canceled')),
	reason             VARCHAR(32),               -- not_eligible / revoked / review / … (see docs)
	paying_org_id      UUID,                      -- no FK: history
	first_payment_id   UUID,
	currency           VARCHAR(3),                -- of the paying subscription
	counted_minor      BIGINT,                    -- the monthly-equivalent payment the bonus was last computed from
	pending_notice     VARCHAR(24),               -- an email to the referrer not sent yet
	signed_up_at TIMESTAMPTZ, qualified_at TIMESTAMPTZ, hold_until TIMESTAMPTZ,
	activated_at TIMESTAMPTZ, suspended_at TIMESTAMPTZ, ended_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_referral_bonus_org ON referral (bonus_org_id, status);
CREATE INDEX IF NOT EXISTS idx_referral_referrer ON referral (referrer_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_referral_paying_org ON referral (paying_org_id) WHERE paying_org_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_referral_email_norm ON referral (invitee_email_norm);
CREATE INDEX IF NOT EXISTS idx_referral_due ON referral (hold_until) WHERE status = 'on_hold';

-- 4. referral links -----------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS referral_link (
	customer_id  UUID PRIMARY KEY REFERENCES customer(id) ON DELETE CASCADE,
	code         VARCHAR(16) NOT NULL UNIQUE,
	bonus_org_id UUID REFERENCES organization(id) ON DELETE SET NULL,
	short_key    VARCHAR(64),                  -- the lnk.by short link pointing at the sign-up URL, if made
	created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 5. the bonus formula --------------------------------------------------------------------------------
-- rates: units per 100 major currency units of the invitee's monthly-equivalent payment, per currency.
-- maxCounted: the per-referral cap — at most this monthly-equivalent payment (minor units) is counted.
-- milestones: boolean feature -> granted while the bonus org has >= N active referrals (0 = off).
-- ceiling: read-time safety net, the most referral bonus per numeric feature an organization may have.
CREATE TABLE IF NOT EXISTS referral_config (
	id         VARCHAR(16) PRIMARY KEY,
	config     JSONB NOT NULL,
	updated_by UUID,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO referral_config (id, config) VALUES ('default', '{
	"maxReferrals": 10,
	"holdDays": 30,
	"rates": {"USD": {"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}},
	"maxCounted": {"USD": 10000},
	"milestones": {"custom_keys": 3},
	"ceiling": {"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100}
}') ON CONFLICT (id) DO NOTHING;

COMMIT;
