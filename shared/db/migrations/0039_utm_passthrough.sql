-- 0039_utm_passthrough: forward utm_* (and a QR scan's qr=<ref>, translated to utm_medium=qr +
-- utm_source=<ref>) from the short-link request to the target. See docs/UTM.md.
--
--   organization.utm_passthrough  the org-wide default for links that inherit (starts OFF).
--   shorturl.utm_passthrough      per-link override: NULL = inherit the org default, true = on, false = off.
--
-- Every link that exists when this runs is pinned to OFF (false, not NULL), so turning the org default
-- on later never changes where an already-printed QR code or shared link sends people. Links created
-- afterwards get NULL (inherit). Safe to re-run: ADD COLUMN IF NOT EXISTS backfills only once.
--
--   psql "$DB_URL" -f shared/db/migrations/0039_utm_passthrough.sql

BEGIN;

ALTER TABLE organization ADD COLUMN IF NOT EXISTS utm_passthrough BOOLEAN NOT NULL DEFAULT false;

-- Adding the column with DEFAULT false fills every existing row with false; the default is then
-- dropped so new rows start as NULL (inherit).
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS utm_passthrough BOOLEAN DEFAULT false;
ALTER TABLE shorturl ALTER COLUMN utm_passthrough DROP DEFAULT;

COMMIT;
