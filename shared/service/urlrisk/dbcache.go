package urlrisk

import (
	"context"
	"time"

	"github.com/lnk.by/shared/db"
)

// DBCache persists verdicts in the url_verdict table so external (paid) results are deduped
// across short URLs and survive restarts/instances. It fails soft: any DB error is treated
// as a cache miss (Get) or silently dropped (Set), so screening never breaks on cache issues.
type DBCache struct {
	ttl time.Duration
}

func NewDBCache(ttl time.Duration) *DBCache { return &DBCache{ttl: ttl} }

func (c *DBCache) Get(ctx context.Context, key string) (Verdict, bool) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Verdict{}, false
	}
	defer conn.Release()

	var v Verdict
	var risk, scope int16
	err = conn.QueryRow(ctx,
		"SELECT risk, scope, detector, reason FROM url_verdict WHERE cache_key = $1 AND expires_at > now()",
		key).Scan(&risk, &scope, &v.Detector, &v.Reason)
	if err != nil {
		return Verdict{}, false // pgx.ErrNoRows or any error → miss
	}
	v.Risk = Risk(risk)
	v.Scope = Scope(scope)
	return v, true
}

func (c *DBCache) Set(ctx context.Context, key string, v Verdict) {
	conn, err := db.Get(ctx)
	if err != nil {
		return
	}
	defer conn.Release()

	_, _ = conn.Exec(ctx,
		`INSERT INTO url_verdict (cache_key, risk, scope, detector, reason, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (cache_key) DO UPDATE
		 SET risk = $2, scope = $3, detector = $4, reason = $5, expires_at = $6, updated_at = now()`,
		key, int16(v.Risk), int16(v.Scope), v.Detector, v.Reason, time.Now().Add(c.ttl))
}
