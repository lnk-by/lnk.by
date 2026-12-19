-- 0033_qr_custom_refs: a plan switch for choosing a QR code's ref. With it, a new code's ref is the one
-- typed in, or derived from the code's name ("Spring flyer" -> spring-flyer). Without it, refs are assigned
-- in order: qr, qr-2, qr-3, … The number of codes per link stays max_qr_codes_per_link (0032).
--
--   psql "$DB_URL" -f shared/db/migrations/0033_qr_custom_refs.sql
--
-- Safe to re-run.

BEGIN;

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS custom_qr_refs BOOLEAN;  -- NULL = inherit
UPDATE entitlement SET custom_qr_refs = false WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0');
UPDATE entitlement SET custom_qr_refs = true  WHERE id IN ('def:org:1', 'def:usr:1', 'def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3');

COMMIT;
