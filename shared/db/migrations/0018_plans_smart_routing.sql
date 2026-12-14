-- Migration 0018 — plans.smart_routing: gate conditional / transparent routing (routers with
-- conditions or auto mode) behind a plan. Enable it on the paid tiers for existing catalogs.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0018_plans_smart_routing.sql

ALTER TABLE plans ADD COLUMN IF NOT EXISTS smart_routing BOOLEAN NOT NULL DEFAULT false;

UPDATE plans SET smart_routing = true WHERE plan >= 1;
