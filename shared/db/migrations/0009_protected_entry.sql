-- 0009: brand/short-code protections with a superadmin approval workflow.
-- An org requests to protect a domain (look-alike targets get flagged) or a short code
-- (nobody else may register it, e.g. 302.ws/cnn). Only 'approved' rows are enforced.

CREATE TABLE IF NOT EXISTS protected_entry (
	id              UUID PRIMARY KEY,
	kind            VARCHAR(16) NOT NULL CHECK (kind IN ('domain', 'shortcode')),
	value           VARCHAR(255) NOT NULL,
	skeleton        VARCHAR(255) NOT NULL,
	organization_id UUID NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	status          VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
	requested_by    UUID REFERENCES customer(id),
	reviewed_by     UUID REFERENCES customer(id),
	review_note     TEXT NOT NULL DEFAULT '',
	created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_protected_entry_org ON protected_entry (organization_id);
CREATE INDEX IF NOT EXISTS idx_protected_entry_lookup ON protected_entry (kind, status, skeleton);
CREATE UNIQUE INDEX IF NOT EXISTS idx_protected_entry_approved ON protected_entry (kind, skeleton) WHERE status = 'approved';
