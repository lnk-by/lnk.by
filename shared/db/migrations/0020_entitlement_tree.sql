-- 0020_entitlement_tree: split capability out of the `plans` catalog into a self-referential
-- `entitlement` tree, leaving `plan` as a pure billing SKU. See docs/ENTITLEMENTS.md.
--
-- Apply to an existing DB with:
--   psql "$DB_URL" -f shared/db/migrations/0020_entitlement_tree.sql
--
-- Safe to re-run (IF NOT EXISTS / ON CONFLICT DO NOTHING). Existing orgs/customers are NOT
-- back-filled with override bundles — resolution falls back to the tier default when a subject
-- has no bundle, and the bundle is created lazily the first time an override is set.

BEGIN;

-- Pure billing catalog.
CREATE TABLE IF NOT EXISTS plan (
	plan        INT PRIMARY KEY,
	name        VARCHAR(64) NOT NULL,
	price_cents INT NOT NULL DEFAULT 0,
	currency    VARCHAR(3) NOT NULL DEFAULT 'USD',
	created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Capability tree.
CREATE TABLE IF NOT EXISTS entitlement (
	id                    VARCHAR(32) PRIMARY KEY,
	parent_id             VARCHAR(32) REFERENCES entitlement(id) ON DELETE RESTRICT,
	max_short_urls        INT,
	custom_keys           BOOLEAN,
	max_campaigns         INT,
	max_urls_per_campaign INT,
	max_ttl_seconds       INT,
	stats_level           INT,
	smart_routing         BOOLEAN,
	created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_entitlement_parent ON entitlement (parent_id);

-- Seed the roots (root must exist before anything references it as parent).
INSERT INTO entitlement (id, parent_id, max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing) VALUES
	('root', NULL,   25, false, 1, 5, 2592000, 1, false),
	('anon', 'root', 0,  false, 0, 0, 86400,   0, false)
ON CONFLICT (id) DO NOTHING;

-- Carry the old catalog across: billing identity -> plan; capabilities -> the two per-tier
-- default bundles. Preserves any operator customizations to the `plans` rows.
INSERT INTO plan (plan, name, price_cents, currency)
	SELECT plan, name, price_cents, currency FROM plans
ON CONFLICT (plan) DO NOTHING;

INSERT INTO entitlement (id, parent_id, max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing)
	SELECT 'def:org:' || plan, 'root', max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing FROM plans
ON CONFLICT (id) DO NOTHING;

INSERT INTO entitlement (id, parent_id, max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing)
	SELECT 'def:usr:' || plan, 'root', max_short_urls, custom_keys, max_campaigns, max_urls_per_campaign, max_ttl_seconds, stats_level, smart_routing FROM plans
ON CONFLICT (id) DO NOTHING;

-- Subject pointers. organization.plan already exists (migration 0003); customer gets its own.
ALTER TABLE organization ADD COLUMN IF NOT EXISTS entitlement_id VARCHAR(32) REFERENCES entitlement(id);
ALTER TABLE membership   ADD COLUMN IF NOT EXISTS entitlement_id VARCHAR(32) REFERENCES entitlement(id);
ALTER TABLE customer     ADD COLUMN IF NOT EXISTS plan INT NOT NULL DEFAULT 0;
ALTER TABLE customer     ADD COLUMN IF NOT EXISTS entitlement_id VARCHAR(32) REFERENCES entitlement(id);

DROP TRIGGER IF EXISTS set_updated_at_plan_trigger ON plan;
CREATE TRIGGER set_updated_at_plan_trigger BEFORE UPDATE ON plan FOR EACH ROW EXECUTE FUNCTION set_updated_at();
DROP TRIGGER IF EXISTS set_updated_at_entitlement_trigger ON entitlement;
CREATE TRIGGER set_updated_at_entitlement_trigger BEFORE UPDATE ON entitlement FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- The legacy `plans` table is intentionally left in place; a later migration drops it once every
-- deployment runs the new entitlement service.

COMMIT;
