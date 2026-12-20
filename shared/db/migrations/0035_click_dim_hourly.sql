-- 0035_click_dim_hourly: the source (qr | link), qr (code ref) and campaign tag (ref, utm_source,
-- utm_medium, utm_campaign) click breakdowns per UTC hour, so QR scans and tags can be shown over time,
-- by hour of day, on hourly charts, and in the viewer's time zone. Recorded from
-- this migration on; earlier periods keep the per-day breakdowns only (click_dim_daily). Safe to re-run.

CREATE TABLE IF NOT EXISTS click_dim_hourly (
	key    VARCHAR(32)  NOT NULL,
	at     TIMESTAMP    NOT NULL,  -- start of the UTC hour
	dim    VARCHAR(16)  NOT NULL,
	value  VARCHAR(128) NOT NULL,
	clicks INT          NOT NULL DEFAULT 0,
	PRIMARY KEY (key, at, dim, value)
);
CREATE INDEX IF NOT EXISTS idx_click_dim_hourly_at ON click_dim_hourly (at);
