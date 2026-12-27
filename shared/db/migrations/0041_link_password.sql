-- 0041_link_password: password-protected short links (docs/LINK_PASSWORD.md). A link may carry a bcrypt
-- hash of its password (never the password); password_version is bumped on every set/change/remove, so
-- the signed "unlocked" cookies of the previous password stop working. The plan switch link_passwords
-- (on from Starter up, like the other paid toggles) gates SETTING a password; removing one is always
-- allowed. Placeholder feature option + monthly USD price for billing (to be reviewed with pricing).
-- password_page_id optionally picks a custom password page (a landing page of the "password" template);
-- deleting the page falls back to the built-in form (ON DELETE SET NULL). password_remember_seconds is how
-- long a browser stays unlocked after the right password (0 = ask every time, NULL = the platform default,
-- LINK_PASSWORD_REMEMBER, 12 hours unless set); at most 365 days.
--
--   psql "$DB_URL" -f shared/db/migrations/0041_link_password.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS password_hash TEXT;              -- NULL = not protected
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS password_version INT NOT NULL DEFAULT 0;
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS password_page_id UUID REFERENCES landingpage(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_shorturl_password_page ON shorturl(password_page_id);
ALTER TABLE shorturl ADD COLUMN IF NOT EXISTS password_remember_seconds INT
	CONSTRAINT shorturl_password_remember_range CHECK (password_remember_seconds BETWEEN 0 AND 31536000);

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS link_passwords BOOLEAN;      -- NULL = inherit
UPDATE entitlement SET link_passwords = false WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0') AND link_passwords IS NULL;
UPDATE entitlement SET link_passwords = true  WHERE id IN ('def:org:1', 'def:usr:1', 'def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3') AND link_passwords IS NULL;

INSERT INTO feature_option (feature, value, label, sort) VALUES
	('link_passwords', 'false', NULL, 0), ('link_passwords', 'true', NULL, 1)
ON CONFLICT (feature, value) DO NOTHING;

INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES
	('link_passwords', 'false', 'USD', 0), ('link_passwords', 'true', 'USD', 200)
ON CONFLICT (feature, value, currency) DO NOTHING;

COMMIT;
