-- 0036_qr_stats: a plan switch for QR statistics (QR scans vs link clicks, and scans per QR code) that
-- works on its own, also below stats_level 3, so it can be priced and sold separately. Hourly data
-- still needs stats_level 3. On by default from Starter up. Safe to re-run.

ALTER TABLE entitlement ADD COLUMN IF NOT EXISTS qr_stats BOOLEAN;  -- NULL = inherit
UPDATE entitlement SET qr_stats = false WHERE id IN ('root', 'anon', 'anonymous', 'def:org:0', 'def:usr:0');
UPDATE entitlement SET qr_stats = true  WHERE id IN ('def:org:1', 'def:usr:1', 'def:org:2', 'def:usr:2', 'def:org:3', 'def:usr:3');
