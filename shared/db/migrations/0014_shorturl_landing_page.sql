-- Migration 0014 — shorturl.landing_page_id: let a short URL resolve to a landing page.
-- Nullable FK to landingpage; ON DELETE SET NULL so deleting a page detaches its links
-- (they fall back to their own target) instead of cascading the delete.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0014_shorturl_landing_page.sql

ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS landing_page_id UUID;

DO $$ BEGIN
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'shorturl_landing_page_id_fkey') THEN
		ALTER TABLE shorturl ADD CONSTRAINT shorturl_landing_page_id_fkey
			FOREIGN KEY (landing_page_id) REFERENCES landingpage(id) ON DELETE SET NULL;
	END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_shorturl_landing_page ON shorturl(landing_page_id);
