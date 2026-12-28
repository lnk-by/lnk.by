package preview

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// Each override field wins independently; an empty one falls through to the captured value.
func TestApplyPrecedence(t *testing.T) {
	auto := Meta{Title: "Auto", Description: "Auto desc", Image: "/auto.jpg", Generated: true}
	assert.Equal(t, Meta{Title: "Auto", Description: "Auto desc", Image: "/auto.jpg", Generated: true}, Apply(auto, Override{}))
	assert.Equal(t, Meta{Title: "Mine", Description: "Auto desc", Image: "/auto.jpg", Generated: true}, Apply(auto, Override{Title: "Mine"}))
	assert.Equal(t, Meta{Title: "Auto", Description: "My desc", Image: "/mine.jpg"}, Apply(auto, Override{Description: "My desc", Image: "/mine.jpg"}))
}

// withLink runs f with a fresh short link row (the FK target of both preview tables) and an object store
// in a temp dir, returning that dir so the test can look at the files.
func withLink(t *testing.T, key, target string, f func(dir string)) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, []string{"shorturl", "link_preview", "link_preview_override"}, func() {
		conn, err := db.Get(context.Background())
		require.NoError(t, err)
		_, err = conn.Exec(context.Background(), `INSERT INTO shorturl (key, target, status) VALUES ($1, $2, 'active')`, key, target)
		conn.Release()
		require.NoError(t, err)
		f(dir)
	})
}

func pngBytes(t *testing.T, w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// The owner's overrides survive every automatic re-capture: the captured values change underneath, the
// overrides keep winning; a custom image too.
func TestOverrideSurvivesRecapture(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov1", "https://example.com/a", func(dir string) {
		require.NoError(t, Store(ctx, "ov1", Meta{Title: "Old title", Description: "Old desc", Image: "https://example.com/old.png"}))
		_, err := SetOverride(ctx, "ov1", Override{Title: "  My title  "})
		require.NoError(t, err)

		st, err := LoadState(ctx, "ov1")
		require.NoError(t, err)
		assert.Equal(t, "My title", st.Custom.Title, "trimmed")
		assert.Equal(t, "My title", st.Effective.Title)
		assert.Equal(t, "Old desc", st.Effective.Description)
		assert.Equal(t, "Old title", st.Automatic.Title)
		assert.False(t, st.Generated)

		// a re-capture (target change / refresh) rewrites only the captured row
		require.NoError(t, Store(ctx, "ov1", Meta{Title: "New title", Description: "New desc", Image: "https://example.com/new.png"}))
		m, ok := Load(ctx, "ov1")
		require.True(t, ok)
		assert.Equal(t, Meta{Title: "My title", Description: "New desc", Image: "https://example.com/new.png"}, m)

		// a custom image: resized to the messenger-safe JPEG and stored apart from the captured one
		require.NoError(t, SetCustomImage(ctx, nil, "ov1", pngBytes(t, 1600, 800)))
		require.NoError(t, Store(ctx, "ov1", Meta{Title: "Newer", Image: "https://example.com/newer.png"}))
		m, _ = Load(ctx, "ov1")
		assert.True(t, strings.HasPrefix(m.Image, "/landingpages/images/previews/ov1-custom.jpg?v="), m.Image)
		assert.Equal(t, "My title", m.Title, "the image upload keeps the custom text")
		data, err := os.ReadFile(filepath.Join(dir, "landingpages/images/previews/ov1-custom.jpg"))
		require.NoError(t, err)
		img, format, err := image.Decode(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "jpeg", format)
		assert.Equal(t, 1200, img.Bounds().Dx())

		// the batch read (Links list thumbnails) serves the effective preview too
		many, err := LoadMany(ctx, []string{"ov1"}, nil)
		require.NoError(t, err)
		assert.Equal(t, m, many["ov1"])
	})
}

// Reset per field (PUT with that field empty, keeping the image by its versioned path) and for all.
func TestOverrideReset(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov2", "https://example.com/b", func(dir string) {
		require.NoError(t, Store(ctx, "ov2", Meta{Title: "Auto", Description: "Auto desc", Image: "https://example.com/i.png"}))
		_, err := SetOverride(ctx, "ov2", Override{Title: "T", Description: "D"})
		require.NoError(t, err)
		require.NoError(t, SetCustomImage(ctx, nil, "ov2", pngBytes(t, 300, 200)))
		st, _ := LoadState(ctx, "ov2")

		// a path that isn't the current custom image is refused (images come only by upload)
		_, err = SetOverride(ctx, "ov2", Override{Title: "T", Image: "https://evil.example/x.png"})
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = SetOverride(ctx, "ov2", Override{Title: strings.Repeat("x", MaxTitleRunes+1)})
		assert.ErrorIs(t, err, service.ErrValidation)

		// reset the title only
		changed, err := SetOverride(ctx, "ov2", Override{Title: "", Description: "D", Image: st.Custom.Image})
		require.NoError(t, err)
		assert.True(t, changed)
		st, _ = LoadState(ctx, "ov2")
		assert.Equal(t, "Auto", st.Effective.Title)
		assert.Equal(t, "D", st.Effective.Description)
		assert.Contains(t, st.Effective.Image, "ov2-custom.jpg")

		// remove the image only: its file goes too
		_, err = SetOverride(ctx, "ov2", Override{Description: "D"})
		require.NoError(t, err)
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/ov2-custom.jpg"))
		assert.True(t, os.IsNotExist(err))
		st, _ = LoadState(ctx, "ov2")
		assert.Equal(t, "https://example.com/i.png", st.Effective.Image)

		// reset all
		require.NoError(t, SetCustomImage(ctx, nil, "ov2", pngBytes(t, 300, 200)))
		changed, err = ResetOverride(ctx, "ov2")
		require.NoError(t, err)
		assert.True(t, changed)
		st, _ = LoadState(ctx, "ov2")
		assert.Equal(t, Override{}, st.Custom)
		assert.Equal(t, st.Automatic, st.Effective)
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/ov2-custom.jpg"))
		assert.True(t, os.IsNotExist(err))
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = 'ov2'`))

		// non-raster upload is refused
		assert.ErrorIs(t, SetCustomImage(ctx, nil, "ov2", []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")), service.ErrValidation)
	})
}

// A generated card (the target can't be fetched → domain card) is marked generated and redrawn with the
// owner's custom text on the next capture, while the captured title stays automatic.
func TestGeneratedCardUsesCustomText(t *testing.T) {
	ctx := context.Background()
	// a private address: the SSRF guard refuses it at once, so capture falls back to a generated card
	withLink(t, "ov3", "http://127.0.0.1:9/x", func(dir string) {
		card := filepath.Join(dir, "landingpages/images/previews/ov3.jpg")
		Capture("ov3", "http://127.0.0.1:9/x")
		st, err := LoadState(ctx, "ov3")
		require.NoError(t, err)
		require.True(t, st.Generated)
		auto, err := os.ReadFile(card)
		require.NoError(t, err)

		_, err = SetOverride(ctx, "ov3", Override{Title: "A much better headline", Description: "Custom words"})
		require.NoError(t, err)
		Capture("ov3", "http://127.0.0.1:9/x") // what the API does after a text change on a generated card
		custom, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, auto, custom, "the card is redrawn with the custom text")

		st, _ = LoadState(ctx, "ov3")
		assert.Equal(t, "127.0.0.1:9", st.Automatic.Title, "the captured title stays automatic")
		assert.Equal(t, "A much better headline", st.Effective.Title)
		assert.True(t, st.Generated)

		// an override-only link (no captured row) is still served
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, `DELETE FROM link_preview WHERE key = 'ov3'`)
		conn.Release()
		require.NoError(t, err)
		m, ok := Load(ctx, "ov3")
		assert.True(t, ok)
		assert.Equal(t, "A much better headline", m.Title)
	})
}

// Text limits count runes (not bytes), cover the description too, and an unchanged text is reported
// as unchanged (no card redraw needed).
func TestOverrideTextLimits(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov4", "https://example.com/c", func(string) {
		_, err := SetOverride(ctx, "ov4", Override{Description: strings.Repeat("d", MaxDescriptionRunes+1)})
		assert.ErrorIs(t, err, service.ErrValidation)
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = 'ov4'`), "nothing stored on a refused change")

		// exactly at the limit with multi-byte characters: accepted (bytes would exceed it)
		title, desc := strings.Repeat("ж", MaxTitleRunes), strings.Repeat("ü", MaxDescriptionRunes)
		changed, err := SetOverride(ctx, "ov4", Override{Title: title, Description: desc})
		require.NoError(t, err)
		assert.True(t, changed)

		// the same text again (surrounding spaces trimmed): saved, but not a text change
		changed, err = SetOverride(ctx, "ov4", Override{Title: " " + title + " ", Description: desc})
		require.NoError(t, err)
		assert.False(t, changed)

		// resetting a link without overrides is a no-op, not an error
		_, err = ResetOverride(ctx, "ov4")
		require.NoError(t, err)
		changed, err = ResetOverride(ctx, "ov4")
		require.NoError(t, err)
		assert.False(t, changed)
	})
}

// The table's CHECKs back the API limits and the "no empty override row" rule, so a write that bypasses
// SetOverride can't store what the API would refuse.
func TestOverrideTableConstraints(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov8", "https://example.com/h", func(string) {
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		insert := func(title, desc, img string) error {
			_, err := conn.Exec(ctx, `INSERT INTO link_preview_override (key, title, description, image) VALUES ('ov8', $1, $2, $3)
				ON CONFLICT (key) DO UPDATE SET title = $1, description = $2, image = $3`, title, desc, img)
			return err
		}
		assert.ErrorContains(t, insert("", "", ""), "link_preview_override_not_empty")
		assert.ErrorContains(t, insert(strings.Repeat("ж", MaxTitleRunes+1), "", ""), "link_preview_override_title_len")
		assert.ErrorContains(t, insert("", strings.Repeat("ü", MaxDescriptionRunes+1), ""), "link_preview_override_description_len")
		require.NoError(t, insert(strings.Repeat("ж", MaxTitleRunes), strings.Repeat("ü", MaxDescriptionRunes), ""))
		require.NoError(t, insert("", "", "/img/x.png"))
	})
}

// SetCustomImage refuses an empty file, one over the size limit, a non-image, and a file that sniffs as
// an image but can't be decoded — and stores nothing for any of them.
func TestSetCustomImageRejects(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov5", "https://example.com/d", func(dir string) {
		tooBig := append(pngBytes(t, 4, 4), make([]byte, landingpage.MaxImageBytes)...)
		for name, data := range map[string][]byte{
			"empty":       nil,
			"too large":   tooBig,
			"not image":   []byte("plain text, definitely not a picture"),
			"corrupt gif": append([]byte("GIF89a"), bytes.Repeat([]byte{0xff}, 64)...),
		} {
			err := SetCustomImage(ctx, nil, "ov5", data)
			assert.ErrorIs(t, err, service.ErrValidation, name)
		}
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = 'ov5'`))
		_, err := os.Stat(filepath.Join(dir, "landingpages/images/previews/ov5-custom.jpg"))
		assert.True(t, os.IsNotExist(err))
	})
}

// The lazy cleanup of an expired link drops only the captured preview; the owner's overrides (and the
// custom image) stay, so they are back if the link is extended.
func TestCleanupExpiredKeepsOverride(t *testing.T) {
	ctx := context.Background()
	withLink(t, "ov6", "https://example.com/e", func(dir string) {
		require.NoError(t, Store(ctx, "ov6", Meta{Title: "Auto", Image: "https://example.com/i.png"}))
		_, err := SetOverride(ctx, "ov6", Override{Title: "Mine"})
		require.NoError(t, err)
		require.NoError(t, SetCustomImage(ctx, nil, "ov6", pngBytes(t, 300, 200)))
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, `UPDATE shorturl SET valid_from = now() - interval '2 days', valid_until = now() - interval '1 day' WHERE key = 'ov6'`)
		conn.Release()
		require.NoError(t, err)

		CleanupExpired("ov6")
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = 'ov6'`))
		o, err := LoadOverride(ctx, "ov6")
		require.NoError(t, err)
		assert.Equal(t, "Mine", o.Title)
		assert.Equal(t, "/landingpages/images/previews/ov6-custom.jpg", o.Image)
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/ov6-custom.jpg"))
		assert.NoError(t, err, "the custom image file is kept")
	})
}
