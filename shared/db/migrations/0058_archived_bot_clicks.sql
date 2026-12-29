-- 0058_archived_bot_clicks: keep the bots of dropped months apart (docs/CLICK_EVENTS.md, "Click limits and bots").
--
-- shorturl.archived_bot_clicks: the bot clicks among archived_clicks. When retention drops a month it adds
--                               count(*) of the month to archived_clicks and count(*) FILTER (WHERE bot) here,
--                               so total limits and lifetime totals count humans only
--                               (archived_clicks - archived_bot_clicks + the kept NOT bot rows), as Analytics.
--
-- Months dropped before this migration can't be split (their rows are gone): they start at 0 and stay counted
-- as human, which can only make a total limit stop earlier, never later.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0058_archived_bot_clicks.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS archived_bot_clicks BIGINT NOT NULL DEFAULT 0;

COMMIT;
