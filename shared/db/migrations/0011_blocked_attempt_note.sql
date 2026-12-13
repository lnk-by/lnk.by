-- 0011: record the superadmin's human note when a blocked attempt is allowed/re-blocked.
ALTER TABLE blocked_attempt ADD COLUMN IF NOT EXISTS review_note TEXT NOT NULL DEFAULT '';
