-- Migration 0016 — landingpage.router_id: a page sources its action buttons from a router (P2).
-- ON DELETE SET NULL so deleting a router detaches its pages (they just show no buttons).
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0016_landingpage_router.sql

ALTER TABLE landingpage ADD COLUMN IF NOT EXISTS router_id UUID;

ALTER TABLE landingpage DROP CONSTRAINT IF EXISTS landingpage_router_id_fkey;
ALTER TABLE landingpage ADD CONSTRAINT landingpage_router_id_fkey
	FOREIGN KEY (router_id) REFERENCES router(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_landingpage_router ON landingpage(router_id);
