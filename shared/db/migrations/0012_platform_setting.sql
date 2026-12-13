-- Migration 0012 — platform_setting: operator-editable platform configuration.
-- Values override environment variables at runtime; env is the fallback when a key is unset.
-- Non-secret settings only for now (TTLs, support email, toggles); secret values such as API
-- keys are postponed and stay env-only until encryption-at-rest lands.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0012_platform_setting.sql

CREATE TABLE IF NOT EXISTS platform_setting (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	is_secret  BOOLEAN NOT NULL DEFAULT FALSE,
	updated_by UUID REFERENCES customer(id) ON DELETE SET NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
