-- 0048_flows: where visitors go next from a router or a landing page, on the click log (docs/FLOWS.md).
--
-- No counter tables: a flow is read from raw rows like every other statistic (docs/CLICK_EVENTS.md).
--   * click_event gets four nullable columns: how a click arrived at its link (from_router, from_page) and
--     where its link took the visitor (to_router, to_page). A router hop is a click row of the link the
--     router picked.
--   * exit_event holds the exits that are not clicks of a short link (a page's tel:/mailto:/messenger/URL
--     links, a router's password-protected branch). Monthly partitions, created, dropped and archived with
--     click_event's by the click job.
--
-- (0042 is an unused gap: the counter-table design of the unmerged feature/routing-stats branch.)
--
-- Run it with psql (the functions contain $$ … $$ bodies, which some GUI clients split apart):
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0048_flows.sql
--
-- Safe to re-run.

BEGIN;

-- Flows (migration 0048, docs/FLOWS.md): where visitors went next from a router or a landing page. A click
-- row says how the visitor got to its link (from_router: a router picked it inside the redirect; from_page: a
-- page's ?from=p.<id> tag) and where the link took them (to_router: the router it went through; to_page: the
-- page it opened). NULL = not part of a flow, so ordinary clicks cost nothing extra.
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS to_router   UUID;
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS to_page     UUID;
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS from_router UUID;
ALTER TABLE click_event ADD COLUMN IF NOT EXISTS from_page   UUID;

-- Exits that are not a click of a short link: a page's other links (tel:, mailto:, messengers, plain URLs),
-- reported by the page's beacon, and a router's password-protected branch (the visitor is sent to that link,
-- whose own click is recorded when it opens). Humans only. Partitioned by month with click_event: the same
-- partition function creates both, the click job drops and archives both.
CREATE TABLE IF NOT EXISTS exit_event (
	ts        TIMESTAMPTZ  NOT NULL,
	org_id    UUID,                          -- the source's organization; kept in step by triggers
	src_kind  VARCHAR(6)   NOT NULL CHECK (src_kind IN ('router', 'page')),
	src_id    UUID         NOT NULL,         -- the router / landing page; no FK (triggers delete and move rows)
	exit_kind VARCHAR(4)   NOT NULL CHECK (exit_kind IN ('link', 'url')),
	exit_id   VARCHAR(255) NOT NULL,         -- a short link key, or id:<stable id> / the normalized link
	label     VARCHAR(64)                    -- display label as the page showed it
) PARTITION BY RANGE (ts);
CREATE INDEX IF NOT EXISTS idx_exit_event_src ON exit_event (src_id, ts);

-- click_ensure_partition creates the partitions holding the month of `month` (idempotent, race-safe): one of
-- click_event and one of exit_event (migration 0048). Fresh rows become visible to index-only scans sooner
-- with a low insert-triggered autovacuum threshold.
CREATE OR REPLACE FUNCTION click_ensure_partition(month DATE) RETURNS TEXT AS $$
DECLARE
	start_at DATE := date_trunc('month', month)::DATE;
	suffix   TEXT := format('_y%sm%s', to_char(start_at, 'YYYY'), to_char(start_at, 'MM'));
	parent   TEXT;
BEGIN
	FOREACH parent IN ARRAY ARRAY['click_event', 'exit_event'] LOOP
		IF to_regclass(parent || suffix) IS NULL THEN
			BEGIN
				EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)'
					' WITH (autovacuum_vacuum_insert_scale_factor = 0.02)',
					parent || suffix, parent, start_at::TIMESTAMP AT TIME ZONE 'UTC', (start_at + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC');
			EXCEPTION WHEN duplicate_table OR unique_violation THEN
				NULL; -- another session created it first
			END;
		END IF;
	END LOOP;
	RETURN 'click_event' || suffix;
END;
$$ LANGUAGE plpgsql;

SELECT click_ensure_partitions(2);

-- A deleted router or page takes its exit rows with it; one that moves to another organization takes them
-- along (click rows belong to their links and follow the links' own trigger).
CREATE OR REPLACE FUNCTION flow_source_exit_events() RETURNS TRIGGER AS $$
BEGIN
	IF TG_OP = 'DELETE' THEN
		DELETE FROM exit_event WHERE src_kind = TG_ARGV[0] AND src_id = OLD.id;
		RETURN OLD;
	END IF;
	UPDATE exit_event SET org_id = NEW.organization_id WHERE src_kind = TG_ARGV[0] AND src_id = NEW.id;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS landingpage_exit_events_delete ON landingpage;
CREATE TRIGGER landingpage_exit_events_delete AFTER DELETE ON landingpage
	FOR EACH ROW EXECUTE FUNCTION flow_source_exit_events('page');
DROP TRIGGER IF EXISTS landingpage_exit_events_move ON landingpage;
CREATE TRIGGER landingpage_exit_events_move AFTER UPDATE OF organization_id ON landingpage
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION flow_source_exit_events('page');
DROP TRIGGER IF EXISTS router_exit_events_delete ON router;
CREATE TRIGGER router_exit_events_delete AFTER DELETE ON router
	FOR EACH ROW EXECUTE FUNCTION flow_source_exit_events('router');
DROP TRIGGER IF EXISTS router_exit_events_move ON router;
CREATE TRIGGER router_exit_events_move AFTER UPDATE OF organization_id ON router
	FOR EACH ROW WHEN (OLD.organization_id IS DISTINCT FROM NEW.organization_id) EXECUTE FUNCTION flow_source_exit_events('router');

-- An archive file of a dropped month holds the organization's exit rows too.
ALTER TABLE click_archive ADD COLUMN IF NOT EXISTS exits BIGINT NOT NULL DEFAULT 0;

COMMIT;
