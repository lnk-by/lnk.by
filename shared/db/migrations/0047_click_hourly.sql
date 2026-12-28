-- Hourly click rollup (docs/CLICK_EVENTS.md, "Hourly rollup"): one row per link and UTC hour with its human
-- clicks and bots, built by the click job from closed hours of click_event. Totals, the day/hour series and
-- the per-link counts read it for hours before click_rollup_state.through and raw rows after; breakdowns,
-- visitors and exports keep reading raw rows. Hours, not days: charts are drawn in the viewer's zone, and an
-- hour maps onto one local hour in every whole-hour zone (half-hour zones read raw rows).
CREATE TABLE IF NOT EXISTS click_hourly (
	key    VARCHAR(32) NOT NULL,
	hour   TIMESTAMPTZ NOT NULL,
	org_id UUID,
	clicks INT NOT NULL,
	bots   INT NOT NULL,
	PRIMARY KEY (key, hour)
);
CREATE INDEX IF NOT EXISTS click_hourly_org ON click_hourly (org_id, hour) INCLUDE (key, clicks, bots);

-- How far the rollup goes: click_hourly holds every hour before `through`. No row: nothing rolled up yet.
CREATE TABLE IF NOT EXISTS click_rollup_state (
	id      BOOLEAN PRIMARY KEY DEFAULT true CHECK (id),
	through TIMESTAMPTZ NOT NULL
);

-- A deleted link takes its clicks with it (rolled up too); a link that moves takes them along.
CREATE OR REPLACE FUNCTION shorturl_click_events() RETURNS TRIGGER AS $$
BEGIN
	IF TG_OP = 'DELETE' THEN
		DELETE FROM click_event WHERE key = OLD.key;
		DELETE FROM click_hourly WHERE key = OLD.key;
		RETURN OLD;
	END IF;
	UPDATE click_event SET org_id = NEW.organization_id WHERE key = NEW.key;
	UPDATE click_hourly SET org_id = NEW.organization_id WHERE key = NEW.key;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql;
