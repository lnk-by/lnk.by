-- 0022_rename_entitlement_caps: two entitlement capability columns were renamed after 0021 first
-- landed — max_organizations -> max_owned_organizations and max_protected_entries ->
-- max_brand_protections. Run this ONCE on a DB that still has the old column names.
--
--   psql "$DB_URL" -f shared/db/migrations/0022_rename_entitlement_caps.sql
--
-- Plain statements (no DO/$$ block) so any SQL client can run them. If a rename errors with
-- "column ... does not exist", that column was already renamed — skip that line.

ALTER TABLE entitlement RENAME COLUMN max_organizations TO max_owned_organizations;

ALTER TABLE entitlement RENAME COLUMN max_protected_entries TO max_brand_protections;
