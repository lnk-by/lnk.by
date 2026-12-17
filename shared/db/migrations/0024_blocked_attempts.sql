-- 0024_blocked_attempts: a maxBlockedAttempts entitlement (how many flagged URL-creation attempts a
-- user is tolerated before auto-block) plus running blocked_attempts counters on customer and
-- organization that feed it and the superadmin views.
--
--   psql "$DB_URL" -f shared/db/migrations/0024_blocked_attempts.sql

BEGIN;

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_blocked_attempts INT;
UPDATE entitlement SET max_blocked_attempts = 3  WHERE id IN ('root', 'def:org:0', 'def:usr:0');
UPDATE entitlement SET max_blocked_attempts = 1  WHERE id = 'anon';
UPDATE entitlement SET max_blocked_attempts = 5  WHERE id IN ('def:org:1', 'def:usr:1');
UPDATE entitlement SET max_blocked_attempts = 10 WHERE id IN ('def:org:2', 'def:usr:2');
UPDATE entitlement SET max_blocked_attempts = -1 WHERE id IN ('def:org:3', 'def:usr:3');

ALTER TABLE customer     ADD COLUMN IF NOT EXISTS blocked_attempts INT NOT NULL DEFAULT 0;
ALTER TABLE organization ADD COLUMN IF NOT EXISTS blocked_attempts INT NOT NULL DEFAULT 0;

-- Rename the anonymous-floor seed bundle id 'anon' -> 'anonymous' (clearer). Must run after the
-- 'anon'-keyed UPDATE above. No-op on a fresh DB (create.sql already seeds 'anonymous'); safe
-- because nothing inherits from it (no row has parent_id = 'anon').
UPDATE entitlement SET id = 'anonymous' WHERE id = 'anon';

COMMIT;
