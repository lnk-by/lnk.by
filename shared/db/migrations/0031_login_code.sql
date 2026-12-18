-- 0031_login_code: one-time sign-in codes (passwordless). The code is the auth tool; the channel it's
-- delivered over (email now, SMS/WhatsApp later) is just the 'channel' column. One active code per
-- (channel, destination), replaced on each request. Codes are hashed, short-lived, and attempt-capped.
--
--   psql "$DB_URL" -f shared/db/migrations/0031_login_code.sql

BEGIN;

CREATE TABLE IF NOT EXISTS login_code (
	channel     VARCHAR(16)  NOT NULL,          -- 'email' (future: 'sms', 'whatsapp', …)
	destination VARCHAR(255) NOT NULL,          -- normalized target (lowercased email / phone)
	code_hash   TEXT         NOT NULL,          -- bcrypt of the 6-digit code
	expires_at  TIMESTAMPTZ  NOT NULL,
	attempts    INT          NOT NULL DEFAULT 0,
	created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
	PRIMARY KEY (channel, destination)
);

COMMIT;
