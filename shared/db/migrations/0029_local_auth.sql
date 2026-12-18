-- 0029_local_auth: self-contained email+password auth (AUTH_MODE=local). Adds a password hash, an
-- email-verified flag, and a password-changed timestamp (the anchor that makes reset tokens single-
-- use), plus a case-insensitive unique email index for LIVE accounts.
--
-- NOTE: the unique index fails loudly if two live (non-cancelled/deleted) accounts share an email —
-- resolve any such duplicates before running. That hard-fail is intentional.
--
--   psql "$DB_URL" -f shared/db/migrations/0029_local_auth.sql

BEGIN;

ALTER TABLE customer ADD COLUMN IF NOT EXISTS password_hash  TEXT;
ALTER TABLE customer ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE customer ADD COLUMN IF NOT EXISTS pw_changed_at  TIMESTAMPTZ;

CREATE UNIQUE INDEX IF NOT EXISTS idx_customer_email_live
	ON customer (lower(email)) WHERE status NOT IN ('cancelled', 'deleted');

COMMIT;
