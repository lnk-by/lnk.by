-- 0021_entitlement_more_caps: add capability fields for features built after the entitlement tree
-- was frozen — seats, orgs-per-user, landing pages, routers, protected entries, branded QR, form
-- relay, brand protection. See docs/ENTITLEMENTS.md.
--
--   psql "$DB_URL" -f shared/db/migrations/0021_entitlement_more_caps.sql
--
-- Safe to re-run. New columns default to NULL (= inherit from parent); the seed rows below are
-- given concrete values. Custom operator tiers inherit the new floor from 'root'.

BEGIN;

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_seats             INT;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_owned_organizations     INT;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_landing_pages     INT;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_routers           INT;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS max_brand_protections INT;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS custom_qr             BOOLEAN;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS form_relay            BOOLEAN;
ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS brand_protection      BOOLEAN;

-- root (floor) + the free-tier defaults.
UPDATE entitlement SET max_seats = 2, max_owned_organizations = 1, max_landing_pages = 3, max_routers = 1,
	max_brand_protections = 0, custom_qr = false, form_relay = false, brand_protection = false
	WHERE id IN ('root', 'def:org:0', 'def:usr:0');
-- anonymous floor: nothing.
UPDATE entitlement SET max_seats = 0, max_owned_organizations = 0, max_landing_pages = 0, max_routers = 0,
	max_brand_protections = 0, custom_qr = false, form_relay = false, brand_protection = false
	WHERE id = 'anon';
-- Starter.
UPDATE entitlement SET max_seats = 5, max_owned_organizations = 3, max_landing_pages = 25, max_routers = 10,
	max_brand_protections = 3, custom_qr = true, form_relay = true, brand_protection = false
	WHERE id IN ('def:org:1', 'def:usr:1');
-- Pro.
UPDATE entitlement SET max_seats = 25, max_owned_organizations = 10, max_landing_pages = 250, max_routers = 100,
	max_brand_protections = 25, custom_qr = true, form_relay = true, brand_protection = true
	WHERE id IN ('def:org:2', 'def:usr:2');
-- Enterprise (unlimited).
UPDATE entitlement SET max_seats = -1, max_owned_organizations = -1, max_landing_pages = -1, max_routers = -1,
	max_brand_protections = -1, custom_qr = true, form_relay = true, brand_protection = true
	WHERE id IN ('def:org:3', 'def:usr:3');

COMMIT;
