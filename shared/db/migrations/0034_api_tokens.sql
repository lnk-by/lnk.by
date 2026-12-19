-- 0034_api_tokens: API tokens. A member creates a token in an organization; it calls the API as that member,
-- in that organization only. The plan limits how many tokens an organization has (max_api_tokens: 0 = no API
-- access, -1 = unlimited) and which lifetimes a new token may get (api_token_ttls). Design: docs/API_TOKENS.md.
--
--   psql "$DB_URL" -f shared/db/migrations/0034_api_tokens.sql
--
-- Safe to re-run.

BEGIN;

CREATE TABLE IF NOT EXISTS api_token (
	id              UUID PRIMARY KEY,
	organization_id UUID         NOT NULL,
	customer_id     UUID         NOT NULL,
	name            VARCHAR(128) NOT NULL,
	prefix          VARCHAR(16)  NOT NULL,        -- the token's first characters, shown in lists
	token_hash      BYTEA        NOT NULL UNIQUE, -- SHA-256 of the token; the token itself is never stored
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
	last_used_at    TIMESTAMPTZ,
	expires_at      TIMESTAMPTZ,                  -- NULL = never
	-- leaving the organization (or deleting it, or the account) deletes the member's tokens
	FOREIGN KEY (customer_id, organization_id) REFERENCES membership (customer_id, organization_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_api_token_org ON api_token (organization_id);

-- Placeholder numbers, to be reviewed with pricing: Free none, Starter 2, Pro 10, Enterprise unlimited.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_api_tokens INT;  -- NULL = inherit
UPDATE entitlement SET max_api_tokens = 0  WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0');
UPDATE entitlement SET max_api_tokens = 2  WHERE id IN ('def:org:1', 'def:usr:1');
UPDATE entitlement SET max_api_tokens = 10 WHERE id IN ('def:org:2', 'def:usr:2');
UPDATE entitlement SET max_api_tokens = -1 WHERE id IN ('def:org:3', 'def:usr:3');

-- Lifetimes a new token may get: comma-separated <n>h (hours), <n>d (days) or never; the first is the
-- default. A trial can be limited to e.g. '24h,72h' with an org override.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS api_token_ttls VARCHAR(128);  -- NULL = inherit
UPDATE entitlement SET api_token_ttls = '30d,90d,365d'       WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND api_token_ttls IS NULL;
UPDATE entitlement SET api_token_ttls = '30d,90d,365d,never' WHERE id IN ('def:org:1', 'def:usr:1', 'def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3') AND api_token_ttls IS NULL;

COMMIT;
