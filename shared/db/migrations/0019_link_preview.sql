-- Migration 0019 — link_preview: cache a short link's target Open Graph tags (title/description/
-- image), fetched on create, so messenger/social crawlers get a thumbnail card on redirect.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0019_link_preview.sql

CREATE TABLE IF NOT EXISTS link_preview (
	key VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL DEFAULT '',
	fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
