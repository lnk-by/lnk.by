-- Migration 0013 — shorturl_qr: per-link QR-code design (colours, logo, frame, dot style…).
-- The QR encodes the short URL; this stores only its visual styling so it reopens as saved.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0013_shorturl_qr.sql

CREATE TABLE IF NOT EXISTS shorturl_qr (
	key TEXT PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	config JSONB NOT NULL DEFAULT '{}',
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
