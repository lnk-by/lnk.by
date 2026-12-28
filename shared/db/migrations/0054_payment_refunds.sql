-- 0054_payment_refunds: refunds of succeeded payments (docs/BILLING.md, "Refunds").
--
-- A refund is a payment row with kind 'refund' and a negative amount_minor (the billing manager's
-- summary already counts refunds negative). refund_of links it to the payment it refunds; several
-- partial refunds may point to the same payment. reason is the superadmin's required explanation.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0054_payment_refunds.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE payment ADD COLUMN IF NOT EXISTS refund_of UUID REFERENCES payment(id) ON DELETE CASCADE; -- kind 'refund': the payment refunded
ALTER TABLE payment ADD COLUMN IF NOT EXISTS reason TEXT;  -- kind 'refund': why (required, shown in the billing manager)
CREATE INDEX IF NOT EXISTS idx_payment_refund_of ON payment (refund_of) WHERE refund_of IS NOT NULL;
ALTER TABLE payment DROP CONSTRAINT IF EXISTS payment_refund_of_kind;
ALTER TABLE payment ADD CONSTRAINT payment_refund_of_kind CHECK (refund_of IS NULL OR kind = 'refund');

COMMIT;
