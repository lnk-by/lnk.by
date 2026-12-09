-- Migration 0001 — membership-based authorization (PR1).
--
-- Brings an existing database (created before the authorization work) up to the
-- current create.sql schema WITHOUT losing data. Idempotent and transactional:
-- safe to re-run. New databases get everything from create.sql and do not need this.
--
--   psql "$DB_URL" -f shared/db/migrations/0001_membership_authz.sql

BEGIN;

-- Platform-scoped roles (superadmin, later support/billing).
CREATE TABLE IF NOT EXISTS platform_role (
	customer_id UUID NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	role VARCHAR(32) NOT NULL CHECK (role IN ('superadmin')),
	PRIMARY KEY (customer_id, role)
);

-- Org-scoped roles: the many-to-many access source of truth.
CREATE TABLE IF NOT EXISTS membership (
	customer_id UUID NOT NULL REFERENCES customer(id) ON DELETE CASCADE,
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	role VARCHAR(16) NOT NULL CHECK (role IN ('admin', 'member')),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (customer_id, organization_id)
);

-- Short URLs become org-owned, like campaigns and landing pages.
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS organization_id UUID REFERENCES organization(id);

-- Preserve the old single-org model: each customer that belonged to an organization
-- becomes an admin member of it. (No-op where customer.organization_id was NULL or
-- the column is already gone.)
INSERT INTO membership (customer_id, organization_id, role)
SELECT id, organization_id, 'admin'
FROM customer
WHERE organization_id IS NOT NULL
ON CONFLICT DO NOTHING;

-- Drop the old single-org FK on customer (access now comes from membership).
DROP INDEX IF EXISTS idx_customer_by_organization;
ALTER TABLE customer DROP COLUMN IF EXISTS organization_id;

-- Indexes and the updated_at trigger for the new tables.
CREATE INDEX IF NOT EXISTS idx_membership_customer ON membership(customer_id);
CREATE INDEX IF NOT EXISTS idx_membership_org ON membership(organization_id);
CREATE INDEX IF NOT EXISTS idx_shorturl_org ON shorturl(organization_id);

DROP TRIGGER IF EXISTS set_updated_at_membership_trigger ON membership;
CREATE TRIGGER set_updated_at_membership_trigger BEFORE UPDATE ON membership FOR EACH ROW EXECUTE FUNCTION set_updated_at();

COMMIT;
