package preview

import (
	"bytes"
	"context"
	"image"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/landingpage"
)

// versionedImage appends ?v=<fetched_at> to one of OUR re-hosted/card images (a root-relative path) so
// the browser re-fetches it whenever the card is regenerated — the path itself is stable per key, so
// without this a refreshed card keeps serving the old cached bytes. Remote og:image URLs are left alone.
func versionedImage(image string, fetchedAt time.Time) string {
	if !strings.HasPrefix(image, "/") || fetchedAt.IsZero() {
		return image
	}
	sep := "?"
	if strings.Contains(image, "?") {
		sep = "&"
	}
	return image + sep + "v=" + strconv.FormatInt(fetchedAt.Unix(), 10)
}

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
	var fetchedAt time.Time
	if err := conn.QueryRow(ctx, `SELECT title, description, image, fetched_at FROM link_preview WHERE key = $1`, key).
		Scan(&m.Title, &m.Description, &m.Image, &fetchedAt); err != nil {
		return Meta{}, false
	}
	m.Image = versionedImage(m.Image, fetchedAt)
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
		`SELECT lp.key, lp.title, lp.description, lp.image, lp.fetched_at FROM link_preview lp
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
		var fetchedAt time.Time
		if err := rows.Scan(&k, &m.Title, &m.Description, &m.Image, &fetchedAt); err != nil {
			continue
		}
		m.Image = versionedImage(m.Image, fetchedAt)
		if !m.Empty() {
			out[k] = m
		}
	}
	return out, rows.Err()
}

// Refresh re-fetches a target's preview now and caches it (synchronous — used by the manual refresh).
// A fetch failure (timeout / 403 / 404 / LinkedIn-style 999) is NOT surfaced as an error: we fall back
// to a domain card, so the caller always gets a usable preview and never a 500.
func Refresh(ctx context.Context, key, target string) (Meta, error) {
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch failed; using a domain card", "key", key, "error", err)
		m = Meta{}
	}
	resolveImage(ctx, key, target, &m)
	if err := Store(ctx, key, m); err != nil {
		return Meta{}, err
	}
	m.Image = versionedImage(m.Image, time.Now()) // just stored → bust the cache for the returned preview
	return m, nil
}

// Capture fetches and caches a target's preview in the background (call as `go Capture(...)`). Best
// effort: even if the fetch fails or the page ships no tags, we still render a domain card so the link
// gets a thumbnail.
func Capture(key, target string) {
	defer func() { _ = recover() }() // runs in a goroutine — a store/render hiccup must never crash the process
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second) // allow for the image fetch+resize
	defer cancel()
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch failed; using a domain card", "key", key, "error", err)
		m = Meta{}
	}
	resolveImage(ctx, key, target, &m)
	if m.Image == "" {
		return // even the card couldn't be produced (e.g. the store is down) — nothing to cache
	}
	if err := Store(ctx, key, m); err != nil {
		slog.Warn("preview store failed", "key", key, "error", err)
	}
}

// resolveImage makes a parsed preview's image messenger-ready in place: re-host a real og:image, or —
// when the target shipped none, or the fetch failed entirely — render our own branded card from
// whatever we have (title + description + favicon), falling back to just the domain (a monogram card)
// so every link still gets a thumbnail.
func resolveImage(ctx context.Context, key, target string, m *Meta) {
	if m.Image != "" {
		if p := Rehost(ctx, key, m.Image); p != "" {
			m.Image = p
		}
		return
	}
	domain := domainOf(target)
	if m.Title == "" {
		m.Title = domain // give the card a headline (and the served og:title something better than empty)
	}
	if p := generateCardImage(ctx, key, domain, *m); p != "" {
		m.Image = p
	}
}

// generateCardImage renders and stores a fallback preview card for a target that shipped no og:image,
// using a decodable favicon (≥64px) as the icon when there is one, else a domain monogram. It returns
// the stored root-relative URL, or "" on any failure (so the link simply stays image-less).
func generateCardImage(ctx context.Context, key, domain string, m Meta) string {
	var icon image.Image
	if m.Favicon != "" {
		if data, err := fetchImage(ctx, m.Favicon); err == nil {
			if img, _, derr := image.Decode(bytes.NewReader(data)); derr == nil {
				if b := img.Bounds(); b.Dx() >= 64 && b.Dy() >= 64 {
					icon = img
				}
			}
		}
	}
	jpg, err := renderCard(cardData{title: m.Title, description: m.Description, domain: domain, icon: icon})
	if err != nil {
		return ""
	}
	path, err := landingpage.SavePreviewImage(ctx, key, jpg)
	if err != nil {
		return ""
	}
	return path
}

// domainOf is the target's host without a leading "www.", for the card's footer/monogram.
func domainOf(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.TrimPrefix(u.Host, "www.")
}
