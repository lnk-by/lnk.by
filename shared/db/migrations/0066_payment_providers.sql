-- 0066_payment_providers: several payment providers chosen per checkout by geo rules (docs/BILLING.md,
-- "Payment providers"). The customer picks a billing country at checkout; it is kept on the first payment
-- and on the subscription it starts. The rules themselves are the platform setting
-- billing.provider_rules (no schema change: absent = the built-in default).
--
--   psql "$DB_URL" -f shared/db/migrations/0066_payment_providers.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE subscription ADD COLUMN IF NOT EXISTS billing_country VARCHAR(2); -- ISO-3166 alpha-2; NULL before 0066
ALTER TABLE payment      ADD COLUMN IF NOT EXISTS billing_country VARCHAR(2); -- initial payments: the country chosen at checkout

COMMIT;
