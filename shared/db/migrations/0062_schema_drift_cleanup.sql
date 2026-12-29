-- 0062_schema_drift_cleanup: bring a database built by migrations in line with create.sql. A catalog
-- comparison of a migrated database against one built from create.sql found drift no earlier migration
-- covers:
--
-- 1. Missing triggers: set_updated_at_organization_trigger and set_updated_at_landingpage_trigger are in
--    create.sql but were never added by a migration, so updated_at on organization and landingpage was
--    not bumped on UPDATE. Created here exactly as create.sql defines them.
-- 2. Leftovers that create.sql does not have and no code, view or function uses:
--    - table plans: the legacy plan catalog (0006/0007/0018), replaced by plan + entitlement in 0020,
--      which left it in place for "a later migration" to drop: this one;
--    - column entitlement.max_organizations: unreferenced (the real limit is max_owned_organizations);
--    - enum type valid_statuses (active/cancelled/deleted): nothing depends on it.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0062_schema_drift_cleanup.sql
--
-- Safe to re-run.

BEGIN;

DROP TRIGGER IF EXISTS set_updated_at_organization_trigger ON organization;
CREATE TRIGGER set_updated_at_organization_trigger BEFORE UPDATE ON organization FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TRIGGER IF EXISTS set_updated_at_landingpage_trigger ON landingpage;
CREATE TRIGGER set_updated_at_landingpage_trigger BEFORE UPDATE ON landingpage FOR EACH ROW EXECUTE FUNCTION set_updated_at();

DROP TABLE IF EXISTS plans;
ALTER TABLE entitlement DROP COLUMN IF EXISTS max_organizations;
DROP TYPE IF EXISTS valid_statuses;

COMMIT;
