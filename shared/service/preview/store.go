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

// Store upserts a short link's captured (automatic) preview — a new capture: the automatic refresh is
// scheduled one base interval of the link's policy ahead, its counters reset. It never touches the
// link owner's overrides (link_preview_override) nor their "keep this preview" choice (auto_refresh),
// so both survive every re-capture. A password-protected link never gets one (crawlers get a neutral
// page for it, docs/LINK_PASSWORD.md) — checked in the same statement, so a capture that was in flight
// when the password was set can't sneak the target's preview in.
func Store(ctx context.Context, key string, m Meta) error {
	return storeCapture(ctx, key, m, baseIntervalFor(ctx, key))
}

// storeCapture is Store with the link's base refresh interval known (0 = off: nothing scheduled).
func storeCapture(ctx context.Context, key string, m Meta, base time.Duration) error {
	var next *time.Time
	if base > 0 {
		t := time.Now().Add(base)
		next = &t
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx,
		`INSERT INTO link_preview (key, title, description, image, generated, card_icon, source_image, checked_at, next_refresh_at)
		 SELECT $1::text, $2::text, $3::text, $4::text, $5::boolean, $6::bytea, $7::text, now(), $8::timestamptz
		 WHERE NOT EXISTS (SELECT 1 FROM shorturl WHERE key = $1::text AND password_hash IS NOT NULL)
		 ON CONFLICT (key) DO UPDATE SET title = $2, description = $3, image = $4, generated = $5, card_icon = $6,
		   source_image = $7, fetched_at = now(), checked_at = now(), next_refresh_at = $8, unchanged_runs = 0, failed_runs = 0`,
		key, m.Title, m.Description, m.Image, m.Generated, m.CardIcon, m.SourceImage, next)
	return err
}

// Protected reports whether a link is password-protected, so its target preview must not be captured.
// A lookup error counts as protected (fail closed: skipping a preview is harmless).
func Protected(ctx context.Context, key string) bool {
	conn, err := db.Get(ctx)
	if err != nil {
		return true
	}
	defer conn.Release()
	var protected bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM shorturl WHERE key = $1 AND password_hash IS NOT NULL)`, key).Scan(&protected); err != nil {
		return true
	}
	return protected
}

// Forget drops a link's cached preview row and re-hosted thumbnail — used when a password is set on it.
// Best effort.
func Forget(ctx context.Context, key string) {
	if conn, err := db.Get(ctx); err == nil {
		_, _ = conn.Exec(ctx, `DELETE FROM link_preview WHERE key = $1`, key)
		conn.Release()
	}
	if err := landingpage.DeletePreviewImage(ctx, key); err != nil {
		slog.Debug("preview image cleanup skipped", "key", key, "error", err)
	}
}

// Load returns a short link's effective preview — the captured one with the owner's overrides on top
// (what crawlers are served) — or ok=false if there isn't a usable one.
func Load(ctx context.Context, key string) (Meta, bool) {
	st, err := LoadState(ctx, key)
	if err != nil {
		return Meta{}, false
	}
	return st.Effective, !st.Effective.Empty()
}

// LoadMany returns the effective previews (captured + overrides) for the given keys, scoped to an org
// (orgScope nil = all, for a superadmin). One query; keys without a usable preview are simply absent.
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
		`SELECT s.key, `+stateColumns+` FROM shorturl s
		 LEFT JOIN link_preview lp ON lp.key = s.key
		 LEFT JOIN link_preview_override o ON o.key = s.key
		 WHERE s.key = ANY($1) AND ($2::uuid IS NULL OR s.organization_id = $2)
		   AND (lp.key IS NOT NULL OR o.key IS NOT NULL)`,
		keys, orgScope)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var r stateRow
		if err := rows.Scan(append([]any{&k}, r.dest()...)...); err != nil {
			continue
		}
		if m := r.state().Effective; !m.Empty() {
			out[k] = m
		}
	}
	return out, rows.Err()
}

// Refresh re-fetches a target's preview now and caches it (synchronous — used by the manual refresh).
// A fetch failure (timeout / 403 / 404 / LinkedIn-style 999) is NOT surfaced as an error: we fall back
// to a domain card, so the caller always gets a usable preview and never a 500.
func Refresh(ctx context.Context, key, target string) (Meta, error) {
	if Protected(ctx, key) {
		return Meta{}, nil // a protected link has no target preview
	}
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch failed; using a domain card", "key", key, "error", err)
		m = Meta{}
	}
	ov, _ := LoadOverride(ctx, key)
	resolveImage(ctx, key, target, &m, ov)
	if err := Store(ctx, key, m); err != nil {
		return Meta{}, err
	}
	m.Image = versionedImage(m.Image, time.Now()) // just stored → bust the cache for the returned preview
	// the effective preview: the owner's overrides still win
	return Apply(m, ov), nil
}

// Capture fetches and caches a target's preview in the background (call as `go Capture(...)`). Best
// effort: even if the fetch fails or the page ships no tags, we still render a domain card so the link
// gets a thumbnail.
func Capture(key, target string) {
	defer func() { _ = recover() }() // runs in a goroutine — a store/render hiccup must never crash the process
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second) // allow for the image fetch+resize
	defer cancel()
	if Protected(ctx, key) {
		return // never fetch (or re-host) a protected link's target preview
	}
	m, err := Fetch(ctx, target)
	if err != nil {
		slog.Debug("preview fetch failed; using a domain card", "key", key, "error", err)
		m = Meta{}
	}
	ov, _ := LoadOverride(ctx, key)
	resolveImage(ctx, key, target, &m, ov)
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
// so every link still gets a thumbnail. A generated card is drawn with the owner's custom title and
// description when set (ov), so a custom text shows on the card too; the captured text in m stays
// automatic.
func resolveImage(ctx context.Context, key, target string, m *Meta, ov Override) {
	if m.Image != "" {
		m.SourceImage = m.Image
		if p := Rehost(ctx, key, m.Image); p != "" {
			m.Image = p
		}
		return
	}
	domain := domainOf(target)
	if m.Title == "" {
		m.Title = domain // give the card a headline (and the served og:title something better than empty)
	}
	card := *m
	card.Title, card.Description = firstNonEmpty(ov.Title, m.Title), firstNonEmpty(ov.Description, m.Description)
	if p, icon := generateCardImage(ctx, key, domain, card); p != "" {
		m.Image = p
		m.Generated = true
		m.CardIcon = icon
	}
}

// generateCardImage renders and stores a fallback preview card for a target that shipped no og:image,
// using a decodable favicon (≥64px) as the icon when there is one, else a domain monogram. It returns
// the stored root-relative URL, or "" on any failure (so the link simply stays image-less), and the
// icon as a small PNG (nil for a monogram) so the card can be redrawn later without a fetch.
func generateCardImage(ctx context.Context, key, domain string, m Meta) (string, []byte) {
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
	path := saveCard(ctx, key, cardData{title: m.Title, description: m.Description, domain: domain, icon: icon})
	if path == "" {
		return "", nil
	}
	return path, encodeCardIcon(icon)
}

// saveCard renders a card and stores it as the link's captured preview image; "" on any failure.
func saveCard(ctx context.Context, key string, d cardData) string {
	jpg, err := renderCard(d)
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
