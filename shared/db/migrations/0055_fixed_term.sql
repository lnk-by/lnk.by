-- 0055_fixed_term: fixed-term subscriptions (docs/BILLING.md, "Fixed-term subscriptions").
--
-- subscription.periods_billed: which payment the current period is (1 = the first payment); every
--                              successful renewal adds one, a new subscription starts at 1.
-- subscription.term_periods:   NULL = renews until cancelled; N = N payments, then the subscription ends
--                              at the end of payment N's period.
-- subscription.term_then_plan: the (free) plan the organization moves to when the term ends; NULL = Free.
--
-- Existing subscriptions keep renewing as before (term_periods NULL); their periods_billed starts at 1.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0055_fixed_term.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE subscription ADD COLUMN IF NOT EXISTS periods_billed INT NOT NULL DEFAULT 1 CONSTRAINT subscription_periods_billed_check CHECK (periods_billed >= 1);
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS term_periods INT CONSTRAINT subscription_term_periods_check CHECK (term_periods >= 1);
ALTER TABLE subscription ADD COLUMN IF NOT EXISTS term_then_plan INT REFERENCES plan ON DELETE SET NULL;

COMMIT;
