package preview

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"

	"github.com/jackc/pgx/v5"
	xdraw "golang.org/x/image/draw"

	"github.com/lnk.by/shared/db"
)

// ErrNeedsCapture: a link's captured preview can't be redrawn locally — there is none, or it was
// captured before migration 0040, so it is unknown whether the image is our card or a re-hosted
// og:image. The caller re-captures (fetches) instead.
var ErrNeedsCapture = errors.New("preview: no redrawable capture; re-capture needed")

// cardIconSize is the longest side of the stored card icon: the card draws it in a 100px box.
const cardIconSize = 128

// Redraw re-renders a link's generated card from the captured title/description already stored in
// link_preview, with the owner's custom title/description on top — the same rendering as a capture,
// without fetching the site. Used when the custom text changes or is reset, so the card follows at
// once even when the site is down, and never silently picks up changes on the site (that's what an
// explicit refresh is for). A re-hosted og:image carries no text and is left alone (no-op).
func Redraw(ctx context.Context, key, target string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	var title, description string
	var generated *bool
	var iconPNG []byte
	err = conn.QueryRow(ctx, `SELECT title, description, generated, card_icon FROM link_preview WHERE key = $1`, key).
		Scan(&title, &description, &generated, &iconPNG)
	conn.Release()
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNeedsCapture
	case err != nil:
		return err
	case generated == nil:
		return ErrNeedsCapture
	case !*generated:
		return nil
	}
	ov, err := LoadOverride(ctx, key)
	if err != nil {
		return err
	}
	path := saveCard(ctx, key, cardData{
		title:       firstNonEmpty(ov.Title, title),
		description: firstNonEmpty(ov.Description, description),
		domain:      domainOf(target),
		icon:        decodeCardIcon(iconPNG),
	})
	if path == "" {
		return errors.New("preview: card render/save failed")
	}
	conn, err = db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// fetched_at versions the image URL (?v=), so the browser loads the new card
	_, err = conn.Exec(ctx, `UPDATE link_preview SET image = $2, fetched_at = now() WHERE key = $1`, key, path)
	return err
}

// encodeCardIcon shrinks a card's favicon to ≤128px and encodes it as PNG for link_preview.card_icon;
// nil for no icon (a monogram card) or on failure.
func encodeCardIcon(icon image.Image) []byte {
	if icon == nil {
		return nil
	}
	b := icon.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > cardIconSize || h > cardIconSize {
		if w >= h {
			w, h = cardIconSize, max(1, h*cardIconSize/w)
		} else {
			w, h = max(1, w*cardIconSize/h), cardIconSize
		}
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), icon, b, xdraw.Over, nil)
		icon = dst
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, icon); err != nil {
		return nil
	}
	return buf.Bytes()
}

func decodeCardIcon(data []byte) image.Image {
	if len(data) == 0 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return img
}
