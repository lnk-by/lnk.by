-- 0060_referral_contests: monthly and yearly referral contests, overall and per country (docs/REFERRAL_CONTESTS.md).
--
-- 1. referral.confirmed_at / confirmed_country: when a referral's hold completed (it became a confirmed
--    paying friend, active or waiting for a slot) and the bonus organization's expected country at that
--    moment. A friend counts in the contest period of confirmed_at; the entry's country is the country of
--    its first confirmed referral in the period ("frozen"). Backfilled from activated_at / hold_until and
--    today's expected country.
-- 2. organization.contest_announce / contest_person_name / contest_display_name: how a winner may be
--    announced (consent, asked in the app), the person name captured with that answer, and the opt-in public
--    nickname. NULL = not asked yet (announced anonymously).
-- 3. entitlement_grant.source_kind gains 'referral_contest': the prize, a temporary multiplier on the
--    rate-based bonus, one row per organization and feature, valid_until = the end of the prize.
-- 4. referral_contest (one per period × scope × country, created when the period is closed; vacant_places =
--    places a revocation after the close emptied when the rules don't re-award) and referral_contest_entry
--    (the ranking materialized at the close, with the prize of each winner).
-- The contests switch is in the formula (referral_config.config.contests.enabled) and is off by default:
-- nothing here changes behaviour until a superadmin turns it on.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0060_referral_contests.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE referral ADD COLUMN IF NOT EXISTS confirmed_at TIMESTAMPTZ;
ALTER TABLE referral ADD COLUMN IF NOT EXISTS confirmed_country CHAR(2);
UPDATE referral r SET confirmed_at = COALESCE(r.activated_at, r.hold_until), confirmed_country = COALESCE(o.expected_country, '')
  FROM organization o
 WHERE o.id = r.bonus_org_id AND r.confirmed_at IS NULL AND r.status IN ('active', 'waiting', 'suspended', 'ended')
   AND COALESCE(r.activated_at, r.hold_until) IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_referral_confirmed ON referral (confirmed_at) WHERE confirmed_at IS NOT NULL;

ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_announce VARCHAR(12);
ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_person_name VARCHAR(100);
ALTER TABLE organization ADD COLUMN IF NOT EXISTS contest_display_name VARCHAR(40);
ALTER TABLE organization DROP CONSTRAINT IF EXISTS organization_contest_announce_check;
ALTER TABLE organization ADD CONSTRAINT organization_contest_announce_check
	CHECK (contest_announce IN ('person', 'organization', 'nickname', 'anonymous'));

ALTER TABLE entitlement_grant DROP CONSTRAINT IF EXISTS entitlement_grant_source_kind_check;
ALTER TABLE entitlement_grant ADD CONSTRAINT entitlement_grant_source_kind_check
	CHECK (source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest', 'superadmin'));
CREATE UNIQUE INDEX IF NOT EXISTS idx_entitlement_grant_contest ON entitlement_grant (org_id, feature) WHERE source_kind = 'referral_contest';

CREATE TABLE IF NOT EXISTS referral_contest (
	id          UUID PRIMARY KEY,
	period      VARCHAR(5) NOT NULL CHECK (period IN ('month', 'year')),
	starts_at   TIMESTAMPTZ NOT NULL,
	ends_at     TIMESTAMPTZ NOT NULL,
	scope       VARCHAR(8) NOT NULL CHECK (scope IN ('overall', 'country')),
	country     CHAR(2) NOT NULL DEFAULT '',     -- '' for scope = overall
	status      VARCHAR(10) NOT NULL CHECK (status IN ('proposed', 'approved', 'rejected')),
	config      JSONB NOT NULL,                   -- the rules applied at the close (frozen)
	currency    VARCHAR(3) NOT NULL DEFAULT '',   -- tie-break 2 compares amounts paid in it
	test        BOOLEAN NOT NULL DEFAULT false,   -- closed early by "close period now (test)"
	closed_at   TIMESTAMPTZ NOT NULL,
	decided_by  UUID,
	decided_at  TIMESTAMPTZ,
	notified_at TIMESTAMPTZ,                      -- superadmins told the results are ready
	vacant_places INT[] NOT NULL DEFAULT '{}',    -- places whose prize a revocation after the close took away and nobody got (re-award off)
	UNIQUE (period, starts_at, scope, country)
);

-- for databases that ran an earlier draft of this script
ALTER TABLE referral_contest ADD COLUMN IF NOT EXISTS vacant_places INT[] NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS referral_contest_entry (
	contest_id       UUID NOT NULL REFERENCES referral_contest(id) ON DELETE CASCADE,
	org_id           UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	country          CHAR(2) NOT NULL DEFAULT '',  -- frozen: the country of the first confirmed referral in the period
	qualified        INT NOT NULL,
	amount_minor     BIGINT NOT NULL DEFAULT 0,    -- paid in the contest currency only
	mixed            BOOLEAN NOT NULL DEFAULT false, -- some referrals paid in another currency
	last_at          TIMESTAMPTZ,
	rank             INT NOT NULL,
	flags            TEXT[] NOT NULL DEFAULT '{}',
	prize_multiplier NUMERIC(4,2),
	prize_place      INT,                          -- the place the prize is for (the rank at the award; may differ from rank after a re-rank)
	prize_status     VARCHAR(10) CHECK (prize_status IN ('pending', 'active', 'revoked', 'rejected')),
	prize_from       TIMESTAMPTZ,
	prize_until      TIMESTAMPTZ,
	notified_at      TIMESTAMPTZ,                  -- the winner email was sent
	PRIMARY KEY (contest_id, org_id)
);
ALTER TABLE referral_contest_entry ADD COLUMN IF NOT EXISTS prize_place INT; -- for an earlier draft of this script
CREATE INDEX IF NOT EXISTS idx_referral_contest_entry_org ON referral_contest_entry (org_id);

COMMIT;
