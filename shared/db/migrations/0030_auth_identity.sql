-- 0030_auth_identity: links external social logins (Google, Facebook, GitHub, …) to a customer, so
-- one person can sign in with several providers. Keyed by (provider, subject) = the provider's stable
-- user id. See docs/AUTH.md.
--
--   psql "$DB_URL" -f shared/db/migrations/0030_auth_identity.sql

BEGIN;

CREATE TABLE IF NOT EXISTS auth_identity (
	customer_id UUID         NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	provider    VARCHAR(32)  NOT NULL,
	subject     VARCHAR(255) NOT NULL,
	email       VARCHAR(255) NOT NULL DEFAULT '',
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	PRIMARY KEY (provider, subject)
);
CREATE INDEX IF NOT EXISTS idx_auth_identity_customer ON auth_identity (customer_id);

COMMIT;
