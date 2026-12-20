-- 0038_plan_access: custom plans (docs/BILLING.md, phase 3) — who owns, sees and edits a plan, where it
-- is shown and how it is priced; new plan ids from a sequence starting at 1000.
--
--   psql "$DB_URL" -f shared/db/migrations/0038_plan_access.sql
--
-- Existing plans become platform plans for everyone (owner NULL, audience everyone, editors superadmin,
-- section main, pricing fixed). Safe to re-run.

BEGIN;

-- Plan access (docs/BILLING.md, "Who sees and edits a plan"): no plan kinds, just who owns, sees and
-- edits a plan, where it is shown and how it is priced. Existing plans are platform plans for everyone.
ALTER TABLE plan ADD COLUMN IF NOT EXISTS owner_org_id UUID;  -- NULL = a platform plan; no FK: plans are kept as history after their organization is deleted
ALTER TABLE plan ADD COLUMN IF NOT EXISTS audience VARCHAR(8) NOT NULL DEFAULT 'everyone';     -- owner | everyone: who sees it on the plans page
ALTER TABLE plan ADD COLUMN IF NOT EXISTS editors VARCHAR(10) NOT NULL DEFAULT 'superadmin';   -- owner | superadmin: who may change it
ALTER TABLE plan ADD COLUMN IF NOT EXISTS section VARCHAR(4) NOT NULL DEFAULT 'main';          -- main | more: main plan cards or the "Custom plans" section
ALTER TABLE plan ADD COLUMN IF NOT EXISTS pricing VARCHAR(8) NOT NULL DEFAULT 'fixed';         -- fixed (plan_price) | composed (sum of feature prices)
ALTER TABLE plan ADD COLUMN IF NOT EXISTS sort INT NOT NULL DEFAULT 0;
ALTER TABLE plan ADD COLUMN IF NOT EXISTS replaced_by INT;   -- an organization's edit of a plan in use made this newer version
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_audience_check;
ALTER TABLE plan ADD CONSTRAINT plan_audience_check CHECK (audience IN ('owner', 'everyone'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_editors_check;
ALTER TABLE plan ADD CONSTRAINT plan_editors_check CHECK (editors IN ('owner', 'superadmin'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_section_check;
ALTER TABLE plan ADD CONSTRAINT plan_section_check CHECK (section IN ('main', 'more'));
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_pricing_check;
ALTER TABLE plan ADD CONSTRAINT plan_pricing_check CHECK (pricing IN ('fixed', 'composed'));
-- other organizations may pay for an everyone plan, so only superadmins edit it
ALTER TABLE plan DROP CONSTRAINT IF EXISTS plan_everyone_superadmin_check;
ALTER TABLE plan ADD CONSTRAINT plan_everyone_superadmin_check CHECK (audience <> 'everyone' OR editors = 'superadmin');
CREATE INDEX IF NOT EXISTS idx_plan_owner ON plan (owner_org_id) WHERE owner_org_id IS NOT NULL;
-- the seeded plans keep their order
UPDATE plan SET sort = plan WHERE sort = 0 AND plan < 1000;
-- New plans take ids from 1000 up (the seeded ones keep 0–3), so def:org:N / def:usr:N keeps working.
CREATE SEQUENCE IF NOT EXISTS plan_id_seq START WITH 1000 MINVALUE 1000;

COMMIT;
