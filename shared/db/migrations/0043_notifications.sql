-- 0043_notifications: the notification service (docs/NOTIFICATIONS.md) and stored form submissions.
--
--   * schema notify — owned by the notification module (shared/service/notify); no other code touches it:
--       subscription  what an organization wants delivered where (filter, transform, target)
--       outbox        events published by the application, waiting to be dispatched (transactional outbox)
--       delivery      one event (or a batch of clicks) to one target: status, attempts, log
--   * form_submission — landing-page owned: every submission of a form page is stored
--   * entitlement max_notification_subscriptions — notification subscriptions per organization
--
--   psql "$DB_URL" -f shared/db/migrations/0043_notifications.sql
--
-- Safe to re-run.

BEGIN;

CREATE SCHEMA IF NOT EXISTS notify;

CREATE TABLE IF NOT EXISTS notify.subscription (
	id                   UUID PRIMARY KEY,
	org_id               UUID         NOT NULL,           -- no FK: the module owns no other domain's tables; org deletion cleans up via notify.DeleteOrg
	name                 VARCHAR(128) NOT NULL,
	enabled              BOOLEAN      NOT NULL DEFAULT true,
	event_types          TEXT[]       NOT NULL,
	filter               TEXT         NOT NULL DEFAULT '', -- CEL over the event; '' = every event
	preset               VARCHAR(16)  NOT NULL,           -- generic | slack | discord | teams | telegram
	transform            TEXT         NOT NULL DEFAULT '', -- custom jq; '' = the preset's template
	target               JSONB        NOT NULL,           -- url, method, headers, botToken, chatId (secrets: see docs)
	secret               TEXT         NOT NULL,           -- signing secret of generic webhooks
	created_by           UUID,
	consecutive_failures INT          NOT NULL DEFAULT 0,
	failing_since        TIMESTAMPTZ,                      -- first failure of the current failing streak
	disabled_reason      TEXT         NOT NULL DEFAULT '', -- set when the service disabled it (auto-disable)
	created_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
	updated_at           TIMESTAMPTZ  NOT NULL DEFAULT now(),
	CONSTRAINT subscription_preset_check CHECK (preset IN ('generic', 'slack', 'discord', 'teams', 'telegram'))
);
CREATE INDEX IF NOT EXISTS idx_notify_subscription_org ON notify.subscription (org_id);

CREATE TABLE IF NOT EXISTS notify.outbox (
	id         UUID PRIMARY KEY,                  -- the event id
	org_id     UUID        NOT NULL,
	type       VARCHAR(64) NOT NULL,
	payload    JSONB       NOT NULL,              -- the event envelope
	relay      JSONB,                             -- a page's own form relay (url/method/headers), not a subscription
	dedupe_key TEXT UNIQUE,                       -- drops a duplicate of a pending event (e.g. two clicks using up the same limit)
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- events are dispatched oldest first; clicks wait for their batch per organization
CREATE INDEX IF NOT EXISTS idx_notify_outbox_events ON notify.outbox (created_at) WHERE type <> 'link.clicked';
CREATE INDEX IF NOT EXISTS idx_notify_outbox_clicks ON notify.outbox (org_id, created_at) WHERE type = 'link.clicked';

CREATE TABLE IF NOT EXISTS notify.delivery (
	id               UUID PRIMARY KEY,
	org_id           UUID        NOT NULL,
	subscription_id  UUID REFERENCES notify.subscription (id) ON DELETE CASCADE, -- NULL = a page's form relay
	event_id         UUID        NOT NULL,
	event_type       VARCHAR(64) NOT NULL,
	event_count      INT         NOT NULL DEFAULT 1,  -- clicks in a link.clicked batch
	payload          JSONB       NOT NULL,            -- the envelope delivered (transformed at send time)
	relay            JSONB,                           -- the form relay target when subscription_id is NULL
	status           VARCHAR(16) NOT NULL DEFAULT 'pending',
	attempts         INT         NOT NULL DEFAULT 0,
	next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT now(), -- also the lease of a delivery being sent
	last_status_code INT,
	last_error       TEXT        NOT NULL DEFAULT '',
	response_excerpt TEXT        NOT NULL DEFAULT '',
	duration_ms      INT,
	delivered_at     TIMESTAMPTZ,
	created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
	CONSTRAINT delivery_status_check CHECK (status IN ('pending', 'succeeded', 'failed', 'cancelled'))
);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_due ON notify.delivery (next_attempt_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_notify_delivery_subscription ON notify.delivery (subscription_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_event ON notify.delivery (event_id);
CREATE INDEX IF NOT EXISTS idx_notify_delivery_created ON notify.delivery (created_at);

-- Every submission of a form page (docs/NOTIFICATIONS.md, "Form submissions"). No IP address is kept.
CREATE TABLE IF NOT EXISTS form_submission (
	id              UUID PRIMARY KEY,
	landing_page_id UUID        NOT NULL REFERENCES landingpage (id) ON DELETE CASCADE,
	organization_id UUID,
	fields          JSONB       NOT NULL,
	event_id        UUID,                 -- the form.submitted event, to show the relay's delivery status
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_form_submission_page ON form_submission (landing_page_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_form_submission_org ON form_submission (organization_id);

-- Notification subscriptions per organization (placeholder numbers, to be reviewed with pricing):
-- Free 1, Starter 5, Pro 25, Enterprise unlimited.
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_notification_subscriptions INT;  -- NULL = inherit
UPDATE entitlement SET max_notification_subscriptions = 0  WHERE id IN ('anon', 'anonymous') AND max_notification_subscriptions IS NULL;
UPDATE entitlement SET max_notification_subscriptions = 1  WHERE id IN ('root', 'def:org:0', 'def:usr:0') AND max_notification_subscriptions IS NULL;
UPDATE entitlement SET max_notification_subscriptions = 5  WHERE id IN ('def:org:1', 'def:usr:1') AND max_notification_subscriptions IS NULL;
UPDATE entitlement SET max_notification_subscriptions = 25 WHERE id IN ('def:org:2', 'def:usr:2') AND max_notification_subscriptions IS NULL;
UPDATE entitlement SET max_notification_subscriptions = -1 WHERE id IN ('def:org:3', 'def:usr:3') AND max_notification_subscriptions IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_notification_subscriptions', '1', NULL, 0), ('max_notification_subscriptions', '5', NULL, 1),
	('max_notification_subscriptions', '25', NULL, 2), ('max_notification_subscriptions', '-1', 'Unlimited', 3)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_notification_subscriptions', '1', 'USD', 0), ('max_notification_subscriptions', '5', 'USD', 200),
	('max_notification_subscriptions', '25', 'USD', 500), ('max_notification_subscriptions', '-1', 'USD', 1200)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;
