package preview

import (
	"bytes"
	"context"
	"image"
	"log/slog"
	"strings"

	"github.com/lnk.by/shared/service/landingpage"
)

// CaptureLandingPage renders a preview card for a short link that points to one of our own landing
// pages and caches it in link_preview under the link's key — so the redirect's crawler path serves it
// exactly like any other link (no reliance on the baked page's own OG tags, no fetch). The card is
// built from the page's content: title, description, and its hero image (photo/avatar/logo) as the
// icon, else a monogram. Best-effort and synchronous; call as `go` (the caller recovers at the
// goroutine boundary).
func CaptureLandingPage(ctx context.Context, key, label, title, description, imagePath string) {
	if title == "" && description == "" {
		return // nothing worth a card
	}
	var icon image.Image
	if imagePath != "" {
		if data, err := loadCardImage(ctx, imagePath); err == nil {
			if img, _, derr := image.Decode(bytes.NewReader(data)); derr == nil {
				if b := img.Bounds(); b.Dx() >= 64 && b.Dy() >= 64 {
					icon = img
				}
			}
		}
	}
	jpg, err := renderCard(cardData{title: title, description: description, domain: label, icon: icon})
	if err != nil {
		return
	}
	path, err := landingpage.SavePreviewImage(ctx, key, jpg)
	if err != nil {
		slog.Debug("landing-page preview save failed", "key", key, "error", err)
		return
	}
	if err := Store(ctx, key, Meta{Title: title, Description: description, Image: path}); err != nil {
		slog.Warn("landing-page preview store failed", "key", key, "error", err)
	}
}

// loadCardImage reads a card icon source: an external URL via the SSRF-safe client, or a page asset
// read straight from our object store (the common case for an uploaded photo/avatar/logo).
func loadCardImage(ctx context.Context, path string) ([]byte, error) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return fetchImage(ctx, path)
	}
	return landingpage.LoadImageBytes(ctx, path)
}
