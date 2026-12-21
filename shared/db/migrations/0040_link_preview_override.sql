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

COMMIT;
