-- 0022_rename_entitlement_caps: two entitlement capability columns were renamed after 0021 first
-- landed — max_organizations -> max_owned_organizations and max_protected_entries ->
-- max_brand_protections. A DB that applied an earlier 0021 has the old names; this reconciles it.
-- Idempotent: renames when only the old name exists, drops the old when both exist, no-op otherwise.
--
--   psql "$DB_URL" -f shared/db/migrations/0022_rename_entitlement_caps.sql

BEGIN;

DO $$
BEGIN
	IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'entitlement' AND column_name = 'max_organizations') THEN
		IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'entitlement' AND column_name = 'max_owned_organizations') THEN
			ALTER TABLE entitlement DROP COLUMN max_organizations;
		ELSE
			ALTER TABLE entitlement RENAME COLUMN max_organizations TO max_owned_organizations;
		END IF;
	END IF;

	IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'entitlement' AND column_name = 'max_protected_entries') THEN
		IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'entitlement' AND column_name = 'max_brand_protections') THEN
			ALTER TABLE entitlement DROP COLUMN max_protected_entries;
		ELSE
			ALTER TABLE entitlement RENAME COLUMN max_protected_entries TO max_brand_protections;
		END IF;
	END IF;
END $$;

COMMIT;
