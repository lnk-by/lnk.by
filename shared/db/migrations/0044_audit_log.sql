-- 0044_audit_log: the audit log (docs/AUDIT.md). One append-only table, partitioned by month, written in
-- the same transaction as the change where the change is transactional. Old months are archived (gzip JSON
-- Lines, verified) and then their partitions are dropped by the audit job; the archive files are recorded in
-- audit_archive. Org admins see their organization's entries for as many days as the plan's audit_days allows.
--
--   psql "$DB_URL" -f shared/db/migrations/0044_audit_log.sql
--
-- Safe to re-run.

BEGIN;

CREATE TABLE IF NOT EXISTS audit_log (
	id           UUID         NOT NULL,
	occurred_at  TIMESTAMPTZ  NOT NULL,
	org_id       UUID,                       -- NULL = platform level (sign-ins, superadmin actions, org.deleted)
	org_name     VARCHAR(255),               -- snapshot, so a deleted organization stays recognizable
	actor_kind   VARCHAR(16)  NOT NULL CHECK (actor_kind IN ('user', 'api_token', 'system', 'support', 'anonymous')),
	actor_id     UUID,                       -- the user (also for api_token and support)
	actor_email  VARCHAR(255),               -- snapshot; replaced by 'deleted user #…' after the grace period
	token_id     UUID,                       -- api_token: which token
	token_name   VARCHAR(128),               -- api_token: its name (snapshot)
	actor_system VARCHAR(64),                -- system: the component (billing.renewal, urlrisk, audit, …)
	action       VARCHAR(96)  NOT NULL,      -- dotted name: link.updated, member.added, auth.login.failed, api.post
	object_type  VARCHAR(48),
	object_id    VARCHAR(128),
	object_label VARCHAR(255),               -- snapshot (name, key, email)
	changes      JSONB,                      -- {"field": {"before": …, "after": …}}; secrets redacted
	result       VARCHAR(8)   NOT NULL DEFAULT 'success' CHECK (result IN ('success', 'failure')),
	http_status  SMALLINT,
	route        VARCHAR(160),               -- automatic entries: "PUT /shorturls/:id" (the route template, never the raw path)
	client_ip    INET,
	user_agent   VARCHAR(512),
	request_id   VARCHAR(64),
	PRIMARY KEY (occurred_at, id)
) PARTITION BY RANGE (occurred_at);

-- Keyset paging is on (occurred_at, id) (the primary key); the others serve the per-column filters.
CREATE INDEX IF NOT EXISTS idx_audit_log_org     ON audit_log (org_id, occurred_at, id);
CREATE INDEX IF NOT EXISTS idx_audit_log_actor   ON audit_log (actor_id, occurred_at);
CREATE INDEX IF NOT EXISTS idx_audit_log_action  ON audit_log (action text_pattern_ops, occurred_at);
CREATE INDEX IF NOT EXISTS idx_audit_log_object  ON audit_log (object_type, object_id);
CREATE INDEX IF NOT EXISTS idx_audit_log_ip      ON audit_log (client_ip);
CREATE INDEX IF NOT EXISTS idx_audit_log_request ON audit_log (request_id);

-- audit_ensure_partition creates the partition holding the month of `month` (idempotent, race-safe).
CREATE OR REPLACE FUNCTION audit_ensure_partition(month DATE) RETURNS TEXT AS $$
DECLARE
	start_at DATE := date_trunc('month', month)::DATE;
	name     TEXT := format('audit_log_y%sm%s', to_char(start_at, 'YYYY'), to_char(start_at, 'MM'));
BEGIN
	IF to_regclass(name) IS NULL THEN
		BEGIN
			EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_log FOR VALUES FROM (%L) TO (%L)',
				name, start_at::TIMESTAMP AT TIME ZONE 'UTC', (start_at + INTERVAL '1 month')::TIMESTAMP AT TIME ZONE 'UTC');
		EXCEPTION WHEN duplicate_table OR unique_violation THEN
			NULL; -- another session created it first
		END;
	END IF;
	RETURN name;
END;
$$ LANGUAGE plpgsql;

-- audit_ensure_partitions makes sure the current month and the next `ahead` months have partitions.
CREATE OR REPLACE FUNCTION audit_ensure_partitions(ahead INT) RETURNS VOID AS $$
DECLARE
	i INT;
BEGIN
	FOR i IN 0..ahead LOOP
		PERFORM audit_ensure_partition((date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::DATE);
	END LOOP;
END;
$$ LANGUAGE plpgsql;

-- Append-only: rows are never updated or deleted, except by the two privileged maintenance functions below,
-- which raise a transaction-local flag. (Removing a whole month is a partition DROP by the archive job.) This
-- guards against application code and ad-hoc SQL; in production also REVOKE UPDATE, DELETE, TRUNCATE on
-- audit_log from the application role (docs/AUDIT.md).
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS TRIGGER AS $$
BEGIN
	IF current_setting('audit.privileged', true) = 'on' THEN
		IF TG_OP = 'DELETE' THEN
			RETURN OLD;
		END IF;
		-- the only allowed update is anonymizing the email snapshots (the actor's, and a user object's label)
		IF (to_jsonb(NEW) - 'actor_email' - 'object_label') = (to_jsonb(OLD) - 'actor_email' - 'object_label') THEN
			RETURN NEW;
		END IF;
	END IF;
	RAISE EXCEPTION 'audit_log is append-only (% refused)', TG_OP USING ERRCODE = 'insufficient_privilege';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS audit_log_append_only_trigger ON audit_log;
CREATE TRIGGER audit_log_append_only_trigger BEFORE UPDATE OR DELETE ON audit_log
	FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();

-- audit_purge_org removes a deleted organization's entries from the live partitions (after the grace period).
-- Returns how many rows went. Archived months are not touched (archives are immutable).
CREATE OR REPLACE FUNCTION audit_purge_org(org UUID) RETURNS BIGINT AS $$
DECLARE
	n BIGINT;
BEGIN
	PERFORM set_config('audit.privileged', 'on', true);
	DELETE FROM audit_log WHERE org_id = org;
	GET DIAGNOSTICS n = ROW_COUNT;
	PERFORM set_config('audit.privileged', 'off', true);
	RETURN n;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER;

-- audit_anonymize_user replaces a deleted user's email snapshots with `label` in the live partitions: where
-- they acted, and where they are the object (object_type 'user').
CREATE OR REPLACE FUNCTION audit_anonymize_user(uid UUID, label TEXT) RETURNS BIGINT AS $$
DECLARE
	n BIGINT;
	m BIGINT;
BEGIN
	PERFORM set_config('audit.privileged', 'on', true);
	UPDATE audit_log SET actor_email = label WHERE actor_id = uid AND actor_email IS DISTINCT FROM label;
	GET DIAGNOSTICS n = ROW_COUNT;
	UPDATE audit_log SET object_label = label
	 WHERE object_type = 'user' AND object_id = uid::text AND object_label IS DISTINCT FROM label;
	GET DIAGNOSTICS m = ROW_COUNT;
	n := n + m;
	PERFORM set_config('audit.privileged', 'off', true);
	RETURN n;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER;

SELECT audit_ensure_partitions(2);

-- The archive: one row per written and verified file — the platform file of a month (org_id NULL) and a
-- copy per organization. A month's partition is dropped only after all its files are recorded here.
CREATE TABLE IF NOT EXISTS audit_archive (
	id         UUID         PRIMARY KEY,
	month      DATE         NOT NULL,         -- first day of the month (UTC)
	org_id     UUID,                          -- NULL = the platform file (every entry of the month)
	org_name   VARCHAR(255),
	location   TEXT         NOT NULL,         -- s3://bucket/key or file:///path
	entries    BIGINT       NOT NULL,
	sha256     CHAR(64)     NOT NULL,         -- of the stored (gzip) bytes
	bytes      BIGINT       NOT NULL,
	created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_audit_archive_file ON audit_archive (month, COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::UUID));

-- Plan window: days of audit history an org admin may view (0 = no audit view, -1 = unlimited). Entries
-- older than the window are hidden from org admins, not deleted. Placeholder numbers: Free 0, Starter 30,
-- Pro 365, Enterprise unlimited.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS audit_days INT;  -- NULL = inherit
UPDATE entitlement SET audit_days = 0   WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND audit_days IS NULL;
UPDATE entitlement SET audit_days = 30  WHERE id IN ('def:org:1', 'def:usr:1') AND audit_days IS NULL;
UPDATE entitlement SET audit_days = 365 WHERE id IN ('def:org:2', 'def:usr:2') AND audit_days IS NULL;
UPDATE entitlement SET audit_days = -1  WHERE id IN ('def:org:3', 'def:usr:3') AND audit_days IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('audit_days', '0', NULL, 0), ('audit_days', '30', NULL, 1), ('audit_days', '365', NULL, 2), ('audit_days', '-1', 'Unlimited', 3)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('audit_days', '0', 'USD', 0), ('audit_days', '30', 'USD', 200), ('audit_days', '365', 'USD', 600), ('audit_days', '-1', 'USD', 1200)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;
