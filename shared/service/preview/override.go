package preview

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
)

// Limits of a custom preview text. Messengers cut far earlier; these only stop abuse.
const (
	MaxTitleRunes       = 300
	MaxDescriptionRunes = 1000
)

// Override is the link owner's custom preview, stored in link_preview_override apart from the captured
// preview so that a re-capture never overwrites it. Each field independently: "" = use the captured
// value. Image is the root-relative path of the uploaded (resized) image.
type Override struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Image       string `json:"image"`
}

func (o Override) Empty() bool { return o.Title == "" && o.Description == "" && o.Image == "" }

// State is a link's whole preview: the captured (automatic) values, the owner's overrides and the
// effective result of both (what crawlers get).
type State struct {
	Automatic Meta     `json:"automatic"`
	Custom    Override `json:"custom"`
	Effective Meta     `json:"effective"`
	// Generated: the automatic image is our rendered card (no og:image / a landing page), so a custom
	// title or description is drawn on it. True also when unknown (captured before migration 0040).
	Generated bool `json:"generated"`

	// Automatic refresh (docs/LINK_PREVIEW.md). AutoRefresh is the owner's choice (false = "keep this
	// preview"); CheckedAt is the last time the site was fetched successfully; NextRefreshAt the next
	// automatic refresh (nil = due / not scheduled).
	AutoRefresh   bool       `json:"autoRefresh"`
	CheckedAt     *time.Time `json:"checkedAt"`
	NextRefreshAt *time.Time `json:"nextRefreshAt"`
	// Filled by the API for one link: whether the link can be refreshed automatically at all (a plain
	// http(s) target, not a landing page or router) and its organization's effective interval in days
	// (0 = off for the organization or the platform).
	Refreshable bool `json:"refreshable"`
	RefreshDays int  `json:"refreshDays"`
}

// Apply lays the overrides over a captured preview, field by field.
func Apply(auto Meta, o Override) Meta {
	return Meta{
		Title:       firstNonEmpty(o.Title, auto.Title),
		Description: firstNonEmpty(o.Description, auto.Description),
		Image:       firstNonEmpty(o.Image, auto.Image),
		Generated:   auto.Generated && o.Image == "",
	}
}

// stateColumns reads one link's captured preview and overrides (either may be missing: LEFT JOINs on
// link_preview lp and link_preview_override o), in stateRow.dest order.
const stateColumns = `COALESCE(lp.title, ''), COALESCE(lp.description, ''), COALESCE(lp.image, ''), lp.fetched_at, lp.generated,
	COALESCE(o.title, ''), COALESCE(o.description, ''), COALESCE(o.image, ''), o.updated_at,
	COALESCE(lp.auto_refresh, true), lp.checked_at, lp.next_refresh_at`

type stateRow struct {
	auto        Meta
	fetchedAt   *time.Time
	generated   *bool
	ov          Override
	updatedAt   *time.Time
	autoRefresh bool
	checkedAt   *time.Time
	nextAt      *time.Time
}

func (r *stateRow) dest() []any {
	return []any{&r.auto.Title, &r.auto.Description, &r.auto.Image, &r.fetchedAt, &r.generated,
		&r.ov.Title, &r.ov.Description, &r.ov.Image, &r.updatedAt, &r.autoRefresh, &r.checkedAt, &r.nextAt}
}

func (r *stateRow) state() State {
	auto, ov := r.auto, r.ov
	if r.fetchedAt != nil {
		auto.Image = versionedImage(auto.Image, *r.fetchedAt)
	}
	if r.updatedAt != nil {
		ov.Image = versionedImage(ov.Image, *r.updatedAt)
	}
	auto.Generated = r.generated == nil || *r.generated
	return State{Automatic: auto, Custom: ov, Effective: Apply(auto, ov), Generated: auto.Generated,
		AutoRefresh: r.autoRefresh, CheckedAt: r.checkedAt, NextRefreshAt: r.nextAt}
}

// LoadState returns a link's captured preview, its overrides and the effective preview. A link with
// neither yields an empty State (no error).
func LoadState(ctx context.Context, key string) (State, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return State{}, err
	}
	defer conn.Release()
	var r stateRow
	err = conn.QueryRow(ctx, `SELECT `+stateColumns+` FROM (SELECT $1::varchar AS key) k
		LEFT JOIN link_preview lp ON lp.key = k.key
		LEFT JOIN link_preview_override o ON o.key = k.key`, key).Scan(r.dest()...)
	if err != nil {
		return State{}, err
	}
	return r.state(), nil
}

// LoadOverride returns a link's stored overrides (paths without a cache-busting version); none = empty.
func LoadOverride(ctx context.Context, key string) (Override, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Override{}, err
	}
	defer conn.Release()
	var o Override
	err = conn.QueryRow(ctx, `SELECT title, description, image FROM link_preview_override WHERE key = $1`, key).
		Scan(&o.Title, &o.Description, &o.Image)
	if errors.Is(err, pgx.ErrNoRows) {
		return Override{}, nil
	}
	return o, err
}

// SetOverride replaces a link's overrides. The text is trimmed; "" resets that field to the captured
// value. Image may only be "" (remove the custom image, deleting its file) or the link's current custom
// image (keep it, a ?v= version is ignored): a new image is uploaded with SetCustomImage. All fields
// empty deletes the row. textChanged reports whether the custom title or description changed, so the
// caller can redraw a generated card.
func SetOverride(ctx context.Context, key string, o Override) (textChanged bool, err error) {
	o.Title, o.Description = strings.TrimSpace(o.Title), strings.TrimSpace(o.Description)
	if i := strings.IndexByte(o.Image, '?'); i >= 0 {
		o.Image = o.Image[:i]
	}
	switch {
	case utf8.RuneCountInString(o.Title) > MaxTitleRunes:
		return false, fmt.Errorf("%w: the title is longer than %d characters", service.ErrValidation, MaxTitleRunes)
	case utf8.RuneCountInString(o.Description) > MaxDescriptionRunes:
		return false, fmt.Errorf("%w: the description is longer than %d characters", service.ErrValidation, MaxDescriptionRunes)
	}
	cur, err := LoadOverride(ctx, key)
	if err != nil {
		return false, err
	}
	if o.Image != "" && o.Image != cur.Image {
		return false, fmt.Errorf("%w: upload a new preview image instead of setting its path", service.ErrValidation)
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return false, err
	}
	if o.Empty() {
		_, err = conn.Exec(ctx, `DELETE FROM link_preview_override WHERE key = $1`, key)
	} else {
		_, err = conn.Exec(ctx,
			`INSERT INTO link_preview_override (key, title, description, image) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (key) DO UPDATE SET title = $2, description = $3, image = $4, updated_at = now()`,
			key, o.Title, o.Description, o.Image)
	}
	conn.Release() // before the object-store round-trip
	if err != nil {
		return false, err
	}
	if cur.Image != "" && o.Image == "" {
		_ = landingpage.DeleteCustomPreviewImage(ctx, key)
		landingpage.ForgetUpload(ctx, landingpage.CustomPreviewImageKey(key))
	}
	return cur.Title != o.Title || cur.Description != o.Description, nil
}

// ResetOverride drops all of a link's overrides (and its custom image file): back to automatic.
func ResetOverride(ctx context.Context, key string) (textChanged bool, err error) {
	return SetOverride(ctx, key, Override{})
}

// SetCustomImage makes an uploaded image a link's custom preview image: it must be a raster image
// (JPEG/PNG/GIF/WebP) up to landingpage.MaxImageBytes, and is resized to the same messenger-safe JPEG
// as a captured og:image (≤1200px, <300 KB). The custom title/description are kept. The stored JPEG
// counts against the storage of org (the link's organization; nil = not counted), replacing the
// previous custom image's size (docs/UPLOADS.md).
func SetCustomImage(ctx context.Context, org *uuid.UUID, key string, data []byte) error {
	switch {
	case len(data) == 0:
		return fmt.Errorf("%w: the image is empty", service.ErrValidation)
	case len(data) > landingpage.MaxImageBytes:
		return fmt.Errorf("%w: the image exceeds %d bytes", service.ErrValidation, landingpage.MaxImageBytes)
	case !strings.HasPrefix(http.DetectContentType(data), "image/"):
		return fmt.Errorf("%w: the file is not an image", service.ErrValidation)
	}
	jpg, err := resizeToJPEG(data)
	if err != nil {
		return fmt.Errorf("%w: unsupported image (use JPEG, PNG, GIF or WebP)", service.ErrValidation)
	}
	storeKey := landingpage.CustomPreviewImageKey(key)
	if err := landingpage.CheckStorage(ctx, org, int64(len(jpg)), storeKey); err != nil {
		return err
	}
	path, err := landingpage.SaveCustomPreviewImage(ctx, key, jpg)
	if err != nil {
		return err
	}
	if err := landingpage.RecordUpload(ctx, org, storeKey, landingpage.UploadPreview, int64(len(jpg))); err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx,
		`INSERT INTO link_preview_override (key, image) VALUES ($1, $2)
		 ON CONFLICT (key) DO UPDATE SET image = $2, updated_at = now()`, key, path)
	return err
}

// SetAutoRefresh records the owner's "keep this preview (don't refresh automatically)" choice
// (on = false). A link without a captured preview yet gets an empty row that only carries the choice
// (it serves nothing until a capture fills it; captures keep the choice).
func SetAutoRefresh(ctx context.Context, key string, on bool) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, `INSERT INTO link_preview (key, auto_refresh) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET auto_refresh = $2`, key, on)
	return err
}
