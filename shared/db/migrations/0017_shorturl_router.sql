-- Migration 0017 — shorturl.router_id: resolve a short URL through a router (a transparent
-- decision station). Takes precedence over landing_page_id/target. ON DELETE SET NULL so deleting
-- a router detaches its links (they fall back to their own target).
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0017_shorturl_router.sql

ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS router_id UUID;

ALTER TABLE shorturl DROP CONSTRAINT IF EXISTS shorturl_router_id_fkey;
ALTER TABLE shorturl ADD CONSTRAINT shorturl_router_id_fkey
	FOREIGN KEY (router_id) REFERENCES router(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_shorturl_router ON shorturl(router_id);
