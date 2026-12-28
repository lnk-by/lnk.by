-- 0049_uploads: upload limits per plan — the largest file and the storage an organization may use
-- (docs/ENTITLEMENTS.md; docs/UPLOADS.md).
--
-- entitlement.max_upload_mb: the largest file a member may upload, in MB (1..100).
-- entitlement.storage_mb:    the total size of an organization's stored uploads, in MB; -1 = unlimited.
-- upload: one row per stored upload (page images, custom link-preview images); usage = SUM(bytes).
-- Files stored before this migration are not counted (no rows for them).
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0049_uploads.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_upload_mb INT;  -- NULL = inherit
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS storage_mb INT;     -- NULL = inherit; -1 = unlimited
UPDATE entitlement SET max_upload_mb = 10  WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND max_upload_mb IS NULL;
UPDATE entitlement SET max_upload_mb = 25  WHERE id IN ('def:org:1', 'def:usr:1') AND max_upload_mb IS NULL;
UPDATE entitlement SET max_upload_mb = 50  WHERE id IN ('def:org:2', 'def:usr:2') AND max_upload_mb IS NULL;
UPDATE entitlement SET max_upload_mb = 100 WHERE id IN ('def:org:3', 'def:usr:3') AND max_upload_mb IS NULL;
UPDATE entitlement SET storage_mb = 100   WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND storage_mb IS NULL;
UPDATE entitlement SET storage_mb = 1024  WHERE id IN ('def:org:1', 'def:usr:1') AND storage_mb IS NULL;
UPDATE entitlement SET storage_mb = 10240 WHERE id IN ('def:org:2', 'def:usr:2') AND storage_mb IS NULL;
UPDATE entitlement SET storage_mb = -1    WHERE id IN ('def:org:3', 'def:usr:3') AND storage_mb IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('max_upload_mb', '10', '10 MB', 0), ('max_upload_mb', '25', '25 MB', 1), ('max_upload_mb', '50', '50 MB', 2), ('max_upload_mb', '100', '100 MB', 3),
	('storage_mb', '100', '100 MB', 0), ('storage_mb', '1024', '1 GB', 1), ('storage_mb', '10240', '10 GB', 2), ('storage_mb', '102400', '100 GB', 3),
	('storage_mb', '-1', 'Unlimited', 4)
ON CONFLICT (feature, value) DO NOTHING;
INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('max_upload_mb', '10', 'USD', 0), ('max_upload_mb', '25', 'USD', 100), ('max_upload_mb', '50', 'USD', 200), ('max_upload_mb', '100', 'USD', 400),
	('storage_mb', '100', 'USD', 0), ('storage_mb', '1024', 'USD', 200), ('storage_mb', '10240', 'USD', 600), ('storage_mb', '102400', 'USD', 2000),
	('storage_mb', '-1', 'USD', 4000)
ON CONFLICT (feature, value, currency) DO NOTHING;

CREATE TABLE IF NOT EXISTS upload (
	store_key       VARCHAR(512) PRIMARY KEY,   -- the object's key in the store, e.g. landingpages/images/<org>/<id>.jpg
	organization_id UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	bytes           BIGINT       NOT NULL,      -- the stored size (after an image was shrunk)
	kind            VARCHAR(16)  NOT NULL,      -- image (a page image) | preview (a link's custom preview image)
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_upload_org ON upload (organization_id);

COMMIT;
