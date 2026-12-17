-- 0023_account_moderation: add a 'blocked' status and a free-text status_note to customer and
-- organization, so a superadmin (or auto-moderation) can block/cancel an account or org and record
-- why. Blocking is a soft state — no rows are deleted, so live short links keep working.
--
--   psql "$DB_URL" -f shared/db/migrations/0023_account_moderation.sql

BEGIN;

ALTER TABLE customer DROP CONSTRAINT IF EXISTS customer_status_check;
ALTER TABLE customer ADD CONSTRAINT customer_status_check CHECK (status IN ('active', 'blocked', 'cancelled', 'deleted'));
ALTER TABLE customer ADD COLUMN IF NOT EXISTS status_note TEXT NOT NULL DEFAULT '';

ALTER TABLE organization DROP CONSTRAINT IF EXISTS organization_status_check;
ALTER TABLE organization ADD CONSTRAINT organization_status_check CHECK (status IN ('active', 'blocked', 'cancelled', 'deleted'));
ALTER TABLE organization ADD COLUMN IF NOT EXISTS status_note TEXT NOT NULL DEFAULT '';

COMMIT;
