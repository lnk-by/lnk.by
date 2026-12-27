-- 0045_click_events: one raw row per click instead of counter tables (docs/CLICK_EVENTS.md).
--
-- click_event is append-only and partitioned by month. Every statistic (totals, days, hours, breakdowns,
-- the redirect's click limits) is a query on it. Old months are dropped whole by the click job; before a
-- month goes, its counts are added to shorturl.archived_clicks (so lifetime totals and total limits keep
-- counting) and, for organizations whose plan keeps stats without limit, its rows are archived.
--
-- Starting fresh: the counter tables and their data are dropped; nothing is copied into click_event.
--
-- Run it with psql (the functions contain $$ … $$ bodies, which some GUI clients split apart):
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0045_click_events.sql
--
-- Safe to re-run.

BEGIN;

CREATE TABLE IF NOT EXISTS click_event (
	ts           TIMESTAMPTZ NOT NULL,
	key          VARCHAR(32) NOT NULL,          -- the short link; no FK (a trigger on shorturl deletes and moves rows)
	org_id       UUID,                          -- the link's organization (NULL = a guest link); kept in step by a trigger
	bot          BOOLEAN     NOT NULL DEFAULT false,
	country      VARCHAR(8)  NOT NULL,          -- ISO 3166 alpha-2, or UNKNOWN
	referrer     VARCHAR(64) NOT NULL,          -- normalized host, (direct) or (other)
	device       VARCHAR(8)  NOT NULL,          -- desktop | mobile | tablet | other
	os           VARCHAR(10) NOT NULL,          -- windows | macos | linux | ios | android | chromeos | other
	browser      VARCHAR(8)  NOT NULL,          -- chrome | safari | firefox | edge | opera | ie | other
	qr           VARCHAR(64),                   -- a QR scan's ref ((unknown) when not registered on the link); NULL = not a QR scan
	ref          VARCHAR(64),                   -- ?ref= / ?via=
	utm_source   VARCHAR(64),
	utm_medium   VARCHAR(64),
	utm_campaign VARCHAR(64)
) PARTITION BY RANGE (ts);

-- Per link (charts of a link or a few, the limit checks) and per organization (org-wide charts).
CREATE INDEX IF NOT EXISTS idx_click_event_key ON click_event (key, ts);
CREATE INDEX IF NOT EXISTS idx_click_event_org ON click_event (org_id, ts);

-- click_ensure_partition creates the partition holding the month of `month` (idempotent, race-safe). Fresh
-- rows become visible to index-only scans sooner with a low insert-triggered autovacuum threshold.
CREATE OR REPLACE FUNCTION click_ensure_partition(month DATE) RETURNS TEXT AS $$
DECLARE
	start_at DATE := date_trunc('month', month)::DATE;
	name     TEXT := format('click_event_y%sm%s', to_char(start_at, 'YYYY'), to_char(start_at, 'MM'));
BEGIN
	IF to_regclass(name) IS NULL THEN
		BEGIN
			EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF click_event FOR VALUES FROM (%L) TO (%L)'
				' WITH (autovacuum_vacuum_insert_scale_factor = 0.02)',
				name, start_at::TIMESTAMP AT TIME ZONE 'UTC', (start_at + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC');
		EXCEPTION WHEN duplicate_table OR unique_violation THEN
			NULL; -- another session created it first
		END;
	END IF;
	RETURN name;
END;
$$ LANGUAGE plpgsql;

-- click_ensure_partitions makes sure the current month and the next `ahead` months have partitions.
CREATE OR REPLACE FUNCTION click_ensure_partitions(ahead INT) RETURNS VOID AS $$
DECLARE
	i INT;
BEGIN
	FOR i IN 0..ahead LOOP
		PERFORM click_ensure_partition((date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::DATE);
	END LOOP;
END;
$$ LANGUAGE plpgsql;

SELECT click_ensure_partitions(2);

-- Clicks of months that were dropped: lifetime totals and total limits count them on top of click_event.
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS archived_clicks BIGINT NOT NULL DEFAULT 0;

-- A deleted link takes its clicks with it (a custom key created again starts from zero); a link that moves
-- to another organization (or a guest link that is claimed) takes them along.
CREATE OR REPLACE FUNCTION shorturl_click_events() RETURNS TRIGGER AS $$
BEGIN
	IF TG_OP = 'DELETE' THEN
		DELETE FROM click_event WHERE key = OLD.key;
		RETURN OLD;
	END IF;
	UPDATE click_event SET org_id = NEW.organization_id WHERE key = NEW.key;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS shorturl_click_events_delete ON shorturl;
CREATE TRIGGER shorturl_click_events_delete AFTER DELETE ON shorturl
	FOR EACH ROW EXECUTE FUNCTION shorturl_click_events();
DROP TRIGGER IF EXISTS shorturl_click_events_move ON shorturl;
CREATE TRIGGER shorturl_click_events_move AFTER UPDATE OF organization_id ON shorturl
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION shorturl_click_events();

-- Archive files of dropped months (organizations on plans that keep stats without limit).
CREATE TABLE IF NOT EXISTS click_archive (
	id         UUID         PRIMARY KEY,
	month      DATE         NOT NULL,          -- first day of the month
	org_id     UUID         NOT NULL,
	location   TEXT         NOT NULL,          -- s3://bucket/prefix/key or file:///dir/key
	clicks     BIGINT       NOT NULL,
	sha256     VARCHAR(64)  NOT NULL,
	bytes      BIGINT       NOT NULL,
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
	UNIQUE (month, org_id)
);

-- The counter tables are gone (starting fresh).
DROP TABLE IF EXISTS total_count;
DROP TABLE IF EXISTS daily_count;
DROP TABLE IF EXISTS hourly_count;
DROP TABLE IF EXISTS bot_hourly_count;
DROP TABLE IF EXISTS click_dim_daily;
DROP TABLE IF EXISTS click_dim_hourly;
DROP TABLE IF EXISTS useragent_count;
DROP TABLE IF EXISTS country_count;

COMMIT;
