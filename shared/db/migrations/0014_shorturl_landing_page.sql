-- Migration 0014 — shorturl.landing_page_id: let a short URL resolve to a landing page.
-- Nullable FK to landingpage; ON DELETE SET NULL so deleting a page detaches its links
-- (they fall back to their own target) instead of cascading the delete.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0014_shorturl_landing_page.sql

ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS landing_page_id UUID;

-- DROP-then-ADD is idempotent with only plain statements (no dollar-quoted DO block, which some
-- SQL clients mis-split on the inner ';').
ALTER TABLE shorturl DROP CONSTRAINT IF EXISTS shorturl_landing_page_id_fkey;
ALTER TABLE shorturl ADD CONSTRAINT shorturl_landing_page_id_fkey
	FOREIGN KEY (landing_page_id) REFERENCES landingpage(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_shorturl_landing_page ON shorturl(landing_page_id);
