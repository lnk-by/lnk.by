-- 0065_requests: requests with threads (docs/REQUESTS.md) — a structured request that needs a decision
-- (more capacity, a custom plan, an appeal of a block), its comment thread, and personal inbox items
-- without an organization (an appeal of a blocked account).
--
--   psql "$DB_URL" -f shared/db/migrations/0065_requests.sql
--
-- Safe to re-run.

BEGIN;

-- Requests (docs/REQUESTS.md), owned by shared/service/requests.
--   request          one request: type, who decides, status, the type's payload and what Approve did
--   request_comment  its thread: comments of both sides, the decision note, system notes
CREATE TABLE IF NOT EXISTS request (
	id           UUID PRIMARY KEY,
	org_id       UUID REFERENCES organization(id) ON DELETE CASCADE, -- NULL only for an appeal of a blocked account
	type         VARCHAR(32)  NOT NULL,              -- more_capacity | custom_plan | blocked_appeal | …
	decider      VARCHAR(16)  NOT NULL,              -- org_admins | superadmins
	status       VARCHAR(16)  NOT NULL DEFAULT 'pending',
	requester_id UUID REFERENCES customer(id) ON DELETE SET NULL,
	title        VARCHAR(200) NOT NULL,              -- a one-line summary made by the type
	payload      JSONB        NOT NULL DEFAULT '{}', -- the type's own shape
	dedup_key    VARCHAR(300) NOT NULL DEFAULT '',   -- one pending request per requester × type × key
	result       JSONB,                              -- what Approve did
	parent_id    UUID REFERENCES request(id) ON DELETE SET NULL, -- forwarded from
	decided_by   UUID REFERENCES customer(id) ON DELETE SET NULL,
	decided_at   TIMESTAMPTZ,
	expires_at   TIMESTAMPTZ,                        -- a pending request expires then
	closed_at    TIMESTAMPTZ,                        -- approved, rejected, withdrawn or expired
	created_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
	CONSTRAINT request_status_check CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn', 'expired')),
	CONSTRAINT request_decider_check CHECK (decider IN ('org_admins', 'superadmins')),
	CONSTRAINT request_org_check CHECK (org_id IS NOT NULL OR decider = 'superadmins'),
	CONSTRAINT request_closed_check CHECK ((status = 'pending') = (closed_at IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_request_requester ON request (requester_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_request_org ON request (org_id, status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_request_superadmins ON request (status, created_at DESC) WHERE decider = 'superadmins';
CREATE INDEX IF NOT EXISTS idx_request_expires ON request (expires_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_request_closed ON request (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_request_parent ON request (parent_id) WHERE parent_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS request_comment (
	id         UUID PRIMARY KEY,
	request_id UUID        NOT NULL REFERENCES request(id) ON DELETE CASCADE,
	author_id  UUID REFERENCES customer(id) ON DELETE SET NULL, -- NULL = the system (or a deleted user)
	kind       VARCHAR(16) NOT NULL DEFAULT 'comment',
	body       TEXT        NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT request_comment_kind_check CHECK (kind IN ('comment', 'decision', 'system')),
	CONSTRAINT request_comment_body_check CHECK (char_length(body) BETWEEN 1 AND 2000)
);
CREATE INDEX IF NOT EXISTS idx_request_comment_request ON request_comment (request_id, created_at);

-- A personal inbox item may belong to no organization (a request about a blocked account): only
-- announcements (audience everyone) must have none, and only they and personal items may lack one.
CREATE SCHEMA IF NOT EXISTS notify;
DO $$
BEGIN
	IF to_regclass('notify.inbox_item') IS NOT NULL THEN
		ALTER TABLE notify.inbox_item DROP CONSTRAINT IF EXISTS inbox_item_org_check;
		ALTER TABLE notify.inbox_item ADD CONSTRAINT inbox_item_org_check
			CHECK ((audience <> 'everyone' OR org_id IS NULL) AND (audience IN ('everyone', 'user') OR org_id IS NOT NULL));
	END IF;
END $$;

COMMIT;
