-- Migration 0003 — organization subscription plan (entitlements).
--
-- Adds a numeric plan level to organization: 0 = free, higher = more entitled.
-- Entitlements per plan live in code (service/entitlement); only the level is stored.
-- Idempotent; safe to re-run. New databases get this from create.sql.
--
--   psql "$DB_URL" -f shared/db/migrations/0003_organization_plan.sql

BEGIN;

ALTER TABLE organization ADD COLUMN IF NOT EXISTS plan INT NOT NULL DEFAULT 0;

COMMIT;
