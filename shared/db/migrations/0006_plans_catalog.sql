-- 0006: move plan entitlements from code into a superadmin-managed catalog table.
--
-- Until now, what each numeric plan level granted (name, limits) lived in Go
-- (service/entitlement). This makes tiers data: a superadmin edits names, prices and
-- limits at runtime via the /plans API, with no redeploy. The seed rows below reproduce
-- the previous hardcoded ladder exactly, so behaviour is unchanged at cutover.

CREATE TABLE IF NOT EXISTS plans (
	plan           INT PRIMARY KEY,
	name           VARCHAR(64) NOT NULL,
	price_cents    INT NOT NULL DEFAULT 0,
	currency       VARCHAR(3) NOT NULL DEFAULT 'USD',
	max_short_urls INT NOT NULL DEFAULT 25,
	custom_keys    BOOLEAN NOT NULL DEFAULT false,
	created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO plans (plan, name, price_cents, max_short_urls, custom_keys) VALUES
	(0, 'Free',       0,    25,    false),
	(1, 'Starter',    900,  500,   true),
	(2, 'Pro',        2900, 10000, true),
	(3, 'Enterprise', 9900, -1,    true)
ON CONFLICT (plan) DO NOTHING;
