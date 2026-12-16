package preview

import (
	"context"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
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

// LoadMany returns cached previews for the given keys, scoped to an org (orgScope nil = all, for a
// superadmin). One query; keys without a usable preview are simply absent from the map.
func LoadMany(ctx context.Context, keys []string, orgScope *uuid.UUID) (map[string]Meta, error) {
	out := make(map[string]Meta, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return out, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx,
		`SELECT lp.key, lp.title, lp.description, lp.image FROM link_preview lp
		 JOIN shorturl s ON s.key = lp.key
		 WHERE lp.key = ANY($1) AND ($2::uuid IS NULL OR s.organization_id = $2)`,
		keys, orgScope)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var m Meta
		if err := rows.Scan(&k, &m.Title, &m.Description, &m.Image); err != nil {
			continue
		}
		if !m.Empty() {
			out[k] = m
		}
	}
	return out, rows.Err()
}

// Refresh re-fetches a target's preview now and caches it (synchronous — used by the manual refresh).
func Refresh(ctx context.Context, key, target string) (Meta, error) {
	m, err := Fetch(ctx, target)
	if err != nil {
		return Meta{}, err
	}
	if m.Image != "" {
		if p := Rehost(ctx, key, m.Image); p != "" {
			m.Image = p
		}
	}
	if err := Store(ctx, key, m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// Capture fetches and caches a target's preview in the background (call as `go Capture(...)`). Best
// effort: a failure (unreachable/blocked/no tags) just leaves the link without a cached preview, and
// the redirect falls back to a plain 302.
func Capture(key, target string) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second) // allow for the image fetch+resize
	defer cancel()
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch skipped", "key", key, "error", err)
		return
	}
	if m.Empty() {
		return
	}
	if m.Image != "" {
		if p := Rehost(ctx, key, m.Image); p != "" {
			m.Image = p
		}
	}
	if err := Store(ctx, key, m); err != nil {
		slog.Warn("preview store failed", "key", key, "error", err)
	}
}
