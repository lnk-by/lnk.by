-- Migration 0015 — Router: a page-less decision graph that picks one of N short-URL targets.
-- P2 uses mode=pick (a page renders the branches as buttons); conditions (condition_cel/
-- condition_ui, mode=auto) ship with P3. All targets are short URLs so they stay screened/tracked.
--
-- Apply:
--   psql "$DB_URL" -f shared/db/migrations/0015_router.sql

CREATE TABLE IF NOT EXISTS router (
	id UUID PRIMARY KEY,
	name VARCHAR(255) NOT NULL,
	mode VARCHAR(16) NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto', 'pick')),
	organization_id UUID REFERENCES organization(id),
	customer_id UUID REFERENCES customer(id),
	status VARCHAR(16) CHECK (status IN ('active', 'cancelled', 'deleted')),
	default_target_key VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS router_branch (
	id UUID PRIMARY KEY,
	router_id UUID NOT NULL REFERENCES router(id) ON DELETE CASCADE,
	position INT NOT NULL,
	label VARCHAR(255),
	target_key VARCHAR(32) REFERENCES shorturl(key) ON DELETE SET NULL,
	condition_cel TEXT,
	condition_ui JSONB,
	UNIQUE (router_id, position)
);
CREATE INDEX IF NOT EXISTS idx_router_branch_router ON router_branch(router_id);
CREATE INDEX IF NOT EXISTS idx_router_branch_target ON router_branch(target_key);
