-- Migration 0002 — sealed context (invitations, PR2).
--
-- Adds the sealed_context table used by invitations (and future sealed flows).
-- Idempotent; safe to re-run. New databases get this from create.sql.
--
--   psql "$DB_URL" -f shared/db/migrations/0002_sealed_context.sql

BEGIN;

CREATE TABLE IF NOT EXISTS sealed_context (
	token VARCHAR(32) PRIMARY KEY,
	kind VARCHAR(32) NOT NULL,
	payload JSONB NOT NULL,
	email VARCHAR(255),
	organization_id UUID REFERENCES organization(id),
	created_by UUID REFERENCES customer(id),
	valid_until TIMESTAMPTZ NOT NULL,
	max_uses INT NOT NULL DEFAULT 1,
	used_count INT NOT NULL DEFAULT 0,
	accepted_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_sealed_context_org ON sealed_context(organization_id);

COMMIT;
