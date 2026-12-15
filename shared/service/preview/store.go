package preview

import (
	"context"
	"log/slog"
	"time"

	"github.com/lnk.by/shared/db"
)

// Store upserts a short link's cached preview.
func Store(ctx context.Context, key string, m Meta) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx,
		`INSERT INTO link_preview (key, title, description, image) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (key) DO UPDATE SET title = $2, description = $3, image = $4, fetched_at = now()`,
		key, m.Title, m.Description, m.Image)
	return err
}

// Load returns a short link's cached preview, or ok=false if there isn't a usable one.
func Load(ctx context.Context, key string) (Meta, bool) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Meta{}, false
	}
	defer conn.Release()
	var m Meta
	if err := conn.QueryRow(ctx, `SELECT title, description, image FROM link_preview WHERE key = $1`, key).
		Scan(&m.Title, &m.Description, &m.Image); err != nil {
		return Meta{}, false
	}
	return m, !m.Empty()
}

// Capture fetches and caches a target's preview in the background (call as `go Capture(...)`). Best
// effort: a failure (unreachable/blocked/no tags) just leaves the link without a cached preview, and
// the redirect falls back to a plain 302.
func Capture(key, target string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch skipped", "key", key, "error", err)
		return
	}
	if m.Empty() {
		return
	}
	if err := Store(ctx, key, m); err != nil {
		slog.Warn("preview store failed", "key", key, "error", err)
	}
}
