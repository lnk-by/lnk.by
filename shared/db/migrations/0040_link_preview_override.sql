-- Migration 0040 — editable link preview (docs/LINK_PREVIEW.md): the link owner's custom title,
-- description and image for a short link's messenger/social card. Kept apart from link_preview, so an
-- automatic re-capture (target change, refresh, landing-page edit) rewrites the captured values and
-- never touches these. Each field independently: '' = use the captured value.
-- link_preview.generated records whether the captured image is our generated card (no og:image /
-- landing page) rather than a re-hosted og:image, so a custom title/description can re-render that
-- card. NULL = captured before this migration (unknown): treated like a generated card.
-- link_preview.card_icon keeps the favicon drawn on that card, so it is redrawn without a fetch.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0040_link_preview_override.sql
--
-- Safe to re-run.

BEGIN;

CREATE TABLE IF NOT EXISTS link_preview_override (
	key VARCHAR(32) PRIMARY KEY REFERENCES shorturl(key) ON DELETE CASCADE,
	title TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL DEFAULT '',  -- root-relative path of the uploaded, resized image; '' = the captured one
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	-- Same limits as the API (preview.MaxTitleRunes / MaxDescriptionRunes; char_length counts characters).
	CONSTRAINT link_preview_override_title_len CHECK (char_length(title) <= 300),
	CONSTRAINT link_preview_override_description_len CHECK (char_length(description) <= 1000),
	-- An override with nothing in it is stored as no row (SetOverride deletes it).
	CONSTRAINT link_preview_override_not_empty CHECK (title <> '' OR description <> '' OR image <> '')
);

ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS generated BOOLEAN;
-- The favicon drawn on a generated card (PNG, ≤128px; NULL = monogram), so the card is redrawn locally
-- (custom text / reset) without fetching the site again.
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS card_icon BYTEA;

-- Automatic refresh (docs/LINK_PREVIEW.md, "Automatic refresh"). source_image: the target's og:image URL
-- behind a re-hosted image ('' = generated card), to see a change without re-downloading. checked_at: the
-- last successful fetch of the site. auto_refresh: false = the owner keeps this preview (captures never
-- reset it). next_refresh_at: NULL = due (previews captured before this). unchanged_runs / failed_runs
-- stretch the interval of a static page and back off a failing one.
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS source_image TEXT NOT NULL DEFAULT '';
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS checked_at TIMESTAMPTZ;
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS auto_refresh BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS next_refresh_at TIMESTAMPTZ;
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS unchanged_runs SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE link_preview ADD COLUMN IF NOT EXISTS failed_runs SMALLINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_link_preview_next_refresh ON link_preview (next_refresh_at NULLS FIRST) WHERE auto_refresh;

-- The organization's refresh interval: NULL = platform default (PREVIEW_REFRESH_DEFAULT_DAYS), 0 = off,
-- else days (never faster than the plan's preview_refresh_min_days).
ALTER TABLE organization ADD COLUMN IF NOT EXISTS preview_refresh_days SMALLINT;
ALTER TABLE organization DROP CONSTRAINT IF EXISTS organization_preview_refresh_days_check;
ALTER TABLE organization ADD CONSTRAINT organization_preview_refresh_days_check CHECK (preview_refresh_days BETWEEN 0 AND 365);

-- Plan: the fastest automatic link-preview refresh allowed, in days (lower = more): Free 30, Starter 7,
-- Pro and Enterprise 1. Sold as a composable feature (KindDays).
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS preview_refresh_min_days INT;  -- NULL = inherit
UPDATE entitlement SET preview_refresh_min_days = 30 WHERE id IN ('root', 'anonymous', 'def:org:0', 'def:usr:0') AND preview_refresh_min_days IS NULL;
UPDATE entitlement SET preview_refresh_min_days = 7  WHERE id IN ('def:org:1', 'def:usr:1') AND preview_refresh_min_days IS NULL;
UPDATE entitlement SET preview_refresh_min_days = 1  WHERE id IN ('def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3') AND preview_refresh_min_days IS NULL;
INSERT INTO feature_option (feature, value, label, sort) VALUES
	('preview_refresh_min_days', '30', 'Monthly', 0), ('preview_refresh_min_days', '7', 'Weekly', 1), ('preview_refresh_min_days', '1', 'Daily', 2)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('preview_refresh_min_days', '30', 'USD', 0), ('preview_refresh_min_days', '7', 'USD', 100), ('preview_refresh_min_days', '1', 'USD', 300)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;
