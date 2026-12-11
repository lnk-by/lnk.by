-- 0008: persistent cache of URL-risk verdicts (phishing/malware screening).
-- Dedupes verdicts across short URLs and persists external (paid) results so popular/repeat
-- targets aren't re-queried; expires_at drives TTL and periodic re-scan.

CREATE TABLE IF NOT EXISTS url_verdict (
	cache_key  TEXT PRIMARY KEY,
	risk       SMALLINT NOT NULL,
	scope      SMALLINT NOT NULL,
	detector   VARCHAR(32) NOT NULL DEFAULT '',
	reason     TEXT NOT NULL DEFAULT '',
	expires_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_url_verdict_expires ON url_verdict (expires_at);
