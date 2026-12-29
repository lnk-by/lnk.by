-- 0063_inbox_alerts: the in-app inbox and rule-based system alerts (docs/INBOX.md).
--
--   psql "$DB_URL" -f shared/db/migrations/0063_inbox_alerts.sql
--
-- Safe to re-run.

BEGIN;

CREATE SCHEMA IF NOT EXISTS notify;

-- Inbox and system alerts (migration 0063, docs/INBOX.md): part of schema notify, owned by shared/service/notify.
--   alert       one row per organization × alert key × subject: open or resolved (dedup, resolve, cool-down)
--   inbox_item  what a user sees under the bell: from system.alert events (built-in "inbox" delivery) or a
--               superadmin announcement; addressed to an organization's admins, members, one user, or everyone
--   inbox_read  per-user read state
--   inbox_mute  alert types a user muted for themselves
CREATE TABLE IF NOT EXISTS notify.alert (
	id          UUID PRIMARY KEY,
	org_id      UUID         NOT NULL,              -- no FK (module boundary); notify.DeleteOrg cleans up
	key         VARCHAR(64)  NOT NULL,              -- the rule, e.g. router.dead_target
	subject     VARCHAR(128) NOT NULL DEFAULT '',   -- what it is about: a router id, a link key, a meter; '' = the organization
	severity    VARCHAR(8)   NOT NULL,
	audience    VARCHAR(16)  NOT NULL,
	user_id     UUID,                               -- audience = user | user_admins
	title       TEXT         NOT NULL,
	body        TEXT         NOT NULL DEFAULT '',
	link        TEXT         NOT NULL DEFAULT '',   -- an in-app route to the fix
	params      JSONB        NOT NULL DEFAULT '{}', -- the message's parameters (the web translates from them)
	raised_at   TIMESTAMPTZ  NOT NULL,              -- when it was (last) raised with a notification
	seen_at     TIMESTAMPTZ  NOT NULL,              -- the last rule run that found the condition
	resolved_at TIMESTAMPTZ,                        -- NULL = open
	CONSTRAINT alert_severity_check CHECK (severity IN ('info', 'warning', 'problem')),
	CONSTRAINT alert_audience_check CHECK (audience IN ('admins', 'members', 'user', 'user_admins')),
	CONSTRAINT alert_user_check CHECK ((audience IN ('user', 'user_admins')) = (user_id IS NOT NULL)),
	CONSTRAINT alert_unique UNIQUE (org_id, key, subject)
);
CREATE INDEX IF NOT EXISTS idx_notify_alert_key ON notify.alert (key);

CREATE TABLE IF NOT EXISTS notify.inbox_item (
	id          UUID PRIMARY KEY,
	org_id      UUID,                               -- NULL = platform-wide (an announcement to everyone)
	audience    VARCHAR(16)  NOT NULL,
	user_id     UUID,                               -- audience = user | user_admins
	severity    VARCHAR(8)   NOT NULL,
	title       VARCHAR(200) NOT NULL,
	body        TEXT         NOT NULL DEFAULT '',
	link        TEXT         NOT NULL DEFAULT '',
	source      VARCHAR(64)  NOT NULL,              -- the alert key, or 'announcement'
	params      JSONB        NOT NULL DEFAULT '{}',
	alert_id    UUID,                               -- the alert this item reports
	event_id    UUID UNIQUE,                        -- the system.alert event it came from (a re-dispatch adds nothing)
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	resolved_at TIMESTAMPTZ,                        -- the alert cleared
	CONSTRAINT inbox_item_severity_check CHECK (severity IN ('info', 'warning', 'problem')),
	CONSTRAINT inbox_item_audience_check CHECK (audience IN ('admins', 'members', 'user', 'user_admins', 'everyone')),
	CONSTRAINT inbox_item_user_check CHECK ((audience IN ('user', 'user_admins')) = (user_id IS NOT NULL)),
	CONSTRAINT inbox_item_org_check CHECK ((audience = 'everyone') = (org_id IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_org ON notify.inbox_item (org_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_user ON notify.inbox_item (user_id, created_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_everyone ON notify.inbox_item (created_at DESC) WHERE org_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_alert ON notify.inbox_item (alert_id) WHERE alert_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_notify_inbox_item_created ON notify.inbox_item (created_at);

CREATE TABLE IF NOT EXISTS notify.inbox_read (
	item_id UUID        NOT NULL REFERENCES notify.inbox_item (id) ON DELETE CASCADE,
	user_id UUID        NOT NULL,
	read_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (item_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_notify_inbox_read_user ON notify.inbox_read (user_id);

CREATE TABLE IF NOT EXISTS notify.inbox_mute (
	user_id    UUID        NOT NULL,
	key        VARCHAR(64) NOT NULL,                -- an alert key (inbox_item.source)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, key)
);

COMMIT;
