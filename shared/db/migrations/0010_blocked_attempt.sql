-- 0010: log of automatically-blocked shorten attempts (phishing target or reserved short
-- code) so a superadmin can review and override false positives (status='allowed').

CREATE TABLE IF NOT EXISTS blocked_attempt (
	id              UUID PRIMARY KEY,
	kind            VARCHAR(16) NOT NULL CHECK (kind IN ('target', 'shortcode')),
	value           VARCHAR(2048) NOT NULL,
	norm            VARCHAR(2048) NOT NULL,
	reason          TEXT NOT NULL DEFAULT '',
	detector        VARCHAR(32) NOT NULL DEFAULT '',
	organization_id UUID REFERENCES organization(id) ON DELETE SET NULL,
	attempts        INT NOT NULL DEFAULT 1,
	status          VARCHAR(16) NOT NULL DEFAULT 'blocked' CHECK (status IN ('blocked', 'allowed')),
	reviewed_by     UUID REFERENCES customer(id),
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_blocked_attempt_norm ON blocked_attempt (kind, norm);
