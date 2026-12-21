package preview

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
)

// loopbackClient lets the preview fetches reach the test's httptest servers (the real client refuses
// loopback addresses) for the duration of the test.
func loopbackClient(t *testing.T) {
	t.Helper()
	prev := httpClient
	httpClient = func() *http.Client { return &http.Client{Timeout: 5 * time.Second} }
	t.Cleanup(func() { httpClient = prev })
}

// site is an httptest server that counts its requests and serves a page with the given head (plus a
// 96px PNG favicon at /icon.png).
func site(t *testing.T, head *atomic.Value, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	icon := pngBytes(t, 96, 96)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/icon.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(icon)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head>" + head.Load().(string) + "</head><body></body></html>"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A custom-text change or a reset redraws a generated card locally: no request to the site, even when
// it is down; the stored favicon is drawn again.
func TestRedrawWithoutFetch(t *testing.T) {
	ctx := context.Background()
	loopbackClient(t)
	var head atomic.Value
	head.Store(`<title>Site title</title><meta name="description" content="Site description"><link rel="icon" href="/icon.png">`)
	var hits atomic.Int32
	srv := site(t, &head, &hits)
	withLink(t, "rd1", srv.URL+"/page", func(dir string) {
		_, err := Refresh(ctx, "rd1", srv.URL+"/page")
		require.NoError(t, err)
		st, err := LoadState(ctx, "rd1")
		require.NoError(t, err)
		require.True(t, st.Generated)
		assert.Equal(t, "Site title", st.Automatic.Title)
		assert.NotZero(t, hits.Load())
		assert.Positive(t, scanInt(t, `SELECT length(card_icon) FROM link_preview WHERE key = 'rd1'`), "the favicon is kept for a redraw")

		srv.Close() // the site goes down
		fetched := hits.Load()
		card := filepath.Join(dir, "landingpages/images/previews/rd1.jpg")
		before, err := os.ReadFile(card)
		require.NoError(t, err)

		_, err = SetOverride(ctx, "rd1", Override{Title: "Custom"})
		require.NoError(t, err)
		require.NoError(t, Redraw(ctx, "rd1", srv.URL+"/page"))
		custom, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, before, custom, "the card is redrawn with the custom title")

		_, err = ResetOverride(ctx, "rd1")
		require.NoError(t, err)
		require.NoError(t, Redraw(ctx, "rd1", srv.URL+"/page"))
		reset, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, custom, reset, "the reset redraws the captured text")
		assert.Equal(t, before, reset, "same capture, same rendering")

		assert.Equal(t, fetched, hits.Load(), "no request to the site")
		st, err = LoadState(ctx, "rd1")
		require.NoError(t, err)
		assert.Equal(t, "Site title", st.Effective.Title)
	})
}

// A re-hosted og:image isn't touched by a redraw; a link without a redrawable capture asks for one.
func TestRedrawOnlyGeneratedCards(t *testing.T) {
	ctx := context.Background()
	withLink(t, "rd2", "https://example.com/a", func(dir string) {
		assert.ErrorIs(t, Redraw(ctx, "rd2", "https://example.com/a"), ErrNeedsCapture, "nothing captured yet")

		require.NoError(t, Store(ctx, "rd2", Meta{Title: "T", Image: "/landingpages/images/previews/rd2.jpg"}))
		require.NoError(t, Redraw(ctx, "rd2", "https://example.com/a"))
		_, err := os.Stat(filepath.Join(dir, "landingpages/images/previews/rd2.jpg"))
		assert.True(t, os.IsNotExist(err), "an og:image is not replaced by a card")

		execSQL(t, `UPDATE link_preview SET generated = NULL WHERE key = 'rd2'`)
		assert.ErrorIs(t, Redraw(ctx, "rd2", "https://example.com/a"), ErrNeedsCapture, "pre-0040 capture: unknown kind")
	})
}

func scanInt(t *testing.T, sql string, args ...any) int {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

func execSQL(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}
