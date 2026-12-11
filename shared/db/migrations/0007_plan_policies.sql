-- 0007: broaden the plan catalog with more entitlement policies (one column per policy).
--
--   max_campaigns         - active campaigns per org (-1 = unlimited)   [enforced at campaign create]
--   max_urls_per_campaign - short URLs per campaign  (-1 = unlimited)   [enforced at shorturl create]
--   max_ttl_seconds       - max link lifetime        (0  = unlimited)   [NOT yet enforced: valid_until
--                           is not settable at create — see the shorturl TODO; column defined so the
--                           catalog/UI carry it until that is wired]
--   stats_level           - UI reveal only (0 none,1 total,2 +daily,3 +hourly/geo); stats are always
--                           collected, lower tiers just see less in the UI — no backend gating.

ALTER TABLE plans ADD COLUMN IF NOT EXISTS max_campaigns         INT NOT NULL DEFAULT 1;
ALTER TABLE plans ADD COLUMN IF NOT EXISTS max_urls_per_campaign INT NOT NULL DEFAULT 5;
ALTER TABLE plans ADD COLUMN IF NOT EXISTS max_ttl_seconds       INT NOT NULL DEFAULT 0;
ALTER TABLE plans ADD COLUMN IF NOT EXISTS stats_level           INT NOT NULL DEFAULT 1;

-- Give the seeded ladder sensible tier-specific values (no-op if a tier is absent).
UPDATE plans SET max_campaigns = 1,   max_urls_per_campaign = 5,    max_ttl_seconds = 2592000,  stats_level = 1 WHERE plan = 0;
UPDATE plans SET max_campaigns = 10,  max_urls_per_campaign = 100,  max_ttl_seconds = 31536000, stats_level = 2 WHERE plan = 1;
UPDATE plans SET max_campaigns = 100, max_urls_per_campaign = 1000, max_ttl_seconds = 0,        stats_level = 3 WHERE plan = 2;
UPDATE plans SET max_campaigns = -1,  max_urls_per_campaign = -1,   max_ttl_seconds = 0,        stats_level = 3 WHERE plan = 3;
