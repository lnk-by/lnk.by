-- 0056_periods_billed_backfill: count the payments of subscriptions that existed before 0055
-- (docs/BILLING.md, "Fixed-term subscriptions" → "Storage").
--
-- 0055 added subscription.periods_billed with DEFAULT 1, so a subscription on its 25th payment started
-- counting at 1. This sets it to 1 + the succeeded renewal payments of the subscription's current run:
-- renewals after its latest initial payment (the subscription row is reused when an ended subscription
-- is bought again, so older renewals belong to an earlier run). Without an initial payment row every
-- renewal counts.
--
-- Only open-ended live subscriptions (term_periods IS NULL, active or past due): a term's count was set
-- or confirmed by a superadmin and is left alone. The count never goes down (GREATEST), so rows that
-- renewed since 0055 keep their count. Approximate: a renewal that cost 0 has no payment row, so the
-- count may be low; the superadmin term editor's "current payment" stays editable. A payment that
-- succeeded after its subscription ended (billing.payment_after_end) renewed nothing and is not counted.
--
--   psql "$DB_URL" -v ON_ERROR_STOP=1 -f shared/db/migrations/0056_periods_billed_backfill.sql
--
-- Data only (no schema change). Safe to re-run.

BEGIN;

UPDATE subscription s
SET periods_billed = GREATEST(s.periods_billed, 1 + c.renewals)
FROM (
	SELECT s2.id, count(p.id)::int AS renewals
	FROM subscription s2
	LEFT JOIN LATERAL (
		SELECT max(i.created_at) AS started
		FROM payment i
		WHERE i.subscription = s2.id AND i.kind = 'initial' AND i.status = 'succeeded'
	) run ON true
	LEFT JOIN payment p
		ON p.subscription = s2.id AND p.kind = 'renewal' AND p.status = 'succeeded'
		AND (run.started IS NULL OR p.created_at > run.started)
		AND p.message IS DISTINCT FROM 'Paid after the subscription ended; nothing was applied. Refund this payment.'
	WHERE s2.term_periods IS NULL AND s2.status IN ('active', 'past_due')
	GROUP BY s2.id
) c
WHERE s.id = c.id AND 1 + c.renewals > s.periods_billed;

COMMIT;
