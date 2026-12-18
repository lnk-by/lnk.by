-- 0026_blocked_attempt_submitter: attribute a blocked URL attempt to the account that submitted it,
-- so the superadmin can drill from a flagged user to the specific URLs they tried. Nullable (anonymous
-- "quick shorten" has no account) and ON DELETE SET NULL (keep the evidence if the account is removed).
--
--   psql "$DB_URL" -f shared/db/migrations/0026_blocked_attempt_submitter.sql

BEGIN;

ALTER TABLE blocked_attempt ADD COLUMN IF NOT EXISTS customer_id UUID REFERENCES customer(id) ON DELETE SET NULL;

COMMIT;
