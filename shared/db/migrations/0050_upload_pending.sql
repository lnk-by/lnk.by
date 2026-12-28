-- 0050_upload_pending: direct-to-S3 uploads (docs/UPLOADS.md, "Direct uploads (S3)").
--
-- upload_pending: one row per upload the browser was given a presigned PUT for and that is not completed
-- yet. POST /uploads/:id/complete consumes it (once, by the same organization, before expires_at); expired
-- rows are swept by the preview-refresh job, and the staged objects (uploads/staging/) by the bucket's
-- lifecycle rule.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0050_upload_pending.sql
--
-- Safe to re-run.

BEGIN;

CREATE TABLE IF NOT EXISTS upload_pending (
	id              UUID         PRIMARY KEY,
	organization_id UUID         NOT NULL REFERENCES organization(id) ON DELETE CASCADE,
	customer_id     UUID,                       -- who started it (informational)
	purpose         VARCHAR(32)  NOT NULL,      -- image | preview | … (httpapi upload purposes)
	ref             VARCHAR(255) NOT NULL DEFAULT '', -- what the purpose needs besides the file, e.g. the link of a preview image
	store_key       VARCHAR(512) NOT NULL,      -- uploads/staging/<org>/<id>
	filename        VARCHAR(255) NOT NULL,
	content_type    VARCHAR(255) NOT NULL,
	bytes           BIGINT       NOT NULL,      -- the declared size (signed into the presigned PUT)
	expires_at      TIMESTAMPTZ  NOT NULL,
	created_at      TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_upload_pending_expires ON upload_pending (expires_at);
CREATE INDEX IF NOT EXISTS idx_upload_pending_org ON upload_pending (organization_id);

COMMIT;
