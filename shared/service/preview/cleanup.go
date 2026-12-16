package preview

import (
	"context"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/shorturl"
)

// CleanupExpired drops a short link's cached preview row and re-hosted thumbnail when the link has
// EXPIRED (valid_until in the past). Called lazily when a crawler hits a link that no longer resolves,
// so storage for popular expired links is reclaimed without a periodic sweep. A scheduled
// (not-yet-active), still-active, deleted or unknown link is left untouched. Best-effort; call as `go`.
func CleanupExpired(key string) {
	defer func() { _ = recover() }() // runs in a goroutine — never let a store/DB hiccup crash the process
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	su, err := service.Retrieve(ctx, shorturl.RetrieveSQL, key, nil,
		func(u *shorturl.ShortURL) (*shorturl.ShortURL, error) { return u, nil })
	if err != nil || su.ValidUntil.IsZero() || su.ValidUntil.After(time.Now().UTC()) {
		return // missing/deleted, no expiry, or still active/scheduled — keep the preview
	}

	if conn, cerr := db.Get(ctx); cerr == nil {
		_, _ = conn.Exec(ctx, `DELETE FROM link_preview WHERE key = $1`, key)
		conn.Release()
	}
	_ = landingpage.DeletePreviewImage(ctx, key)
}
