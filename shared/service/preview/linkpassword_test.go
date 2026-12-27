package preview

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// A password-protected link never gets a target preview (docs/LINK_PASSWORD.md): the manual refresh,
// the background capture and the landing-page card all skip it, and Protected fails closed. The DB is
// started inside the test (this package has no TestMain), and helpers are prefixed linkPassword*.

// The target is a loopback URL: Fetch refuses it, so an unprotected link falls back to a domain card
// (rendered + stored) without any network access — which is the contrast the protected link must not show.
const linkPasswordTarget = "http://127.0.0.1:1/secret"

var linkPasswordSeq int

// linkPasswordNewLink inserts an active link straight into the table (CreateShortURL's URL screening
// rejects a raw-IP target, which is exactly what keeps these tests offline).
func linkPasswordNewLink(t *testing.T, protected bool) string {
	t.Helper()
	ctx := context.Background()
	linkPasswordSeq++
	key := fmt.Sprintf("lpw%d", linkPasswordSeq)
	var hash *string
	if protected {
		h := "$2a$10$notarealhashbutnotnull"
		hash = &h
	}
	conn, err := db.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "INSERT INTO shorturl (key, target, status, password_hash) VALUES ($1, $2, 'active', $3)", key, linkPasswordTarget, hash); err != nil {
		t.Fatal(err)
	}
	return key
}

func linkPasswordPreviewRows(t *testing.T, key string) int {
	t.Helper()
	return testdb.ScanInt(t, "SELECT count(*) FROM link_preview WHERE key = $1", key)
}

// linkPasswordStoredFiles counts the files the object store holds (re-hosted / rendered preview images).
func linkPasswordStoredFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// linkPasswordEnsureDB reuses a DB a package TestMain (another feature's tests) may have started,
// else starts one for this test only — no TestMain here, so merging branches can't produce two.
func linkPasswordEnsureDB(t *testing.T) {
	t.Helper()
	up := func() (ok bool) {
		defer func() {
			if recover() != nil { // db.Get panics on a nil pool
				ok = false
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		conn, err := db.Get(ctx)
		if err == nil {
			conn.Release()
		}
		return err == nil
	}
	if !up() {
		t.Cleanup(testdb.Start(context.Background()))
	}
}

func TestLinkPasswordPreviewPrivacy(t *testing.T) {
	linkPasswordEnsureDB(t)
	dir := t.TempDir()
	prev := landingpage.SetStore(landingpage.NewFileStore(dir))
	defer landingpage.SetStore(prev)

	tables := []string{"landingpage", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		open := linkPasswordNewLink(t, false)
		locked := linkPasswordNewLink(t, true)

		t.Run("Protected", func(t *testing.T) {
			if Protected(ctx, open) {
				t.Error("an unprotected link reported protected")
			}
			if !Protected(ctx, locked) {
				t.Error("a protected link reported unprotected")
			}
			if Protected(ctx, "no-such-key") {
				t.Error("an unknown key reported protected")
			}
			// fail closed: a lookup that can't run counts as protected
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if !Protected(cancelled, open) {
				t.Error("a failed lookup must count as protected")
			}
		})

		t.Run("Refresh", func(t *testing.T) {
			m, err := Refresh(ctx, locked, linkPasswordTarget)
			if err != nil || !m.Empty() {
				t.Errorf("protected Refresh = %+v, %v; want an empty preview, no error", m, err)
			}
			if n := linkPasswordPreviewRows(t, locked); n != 0 {
				t.Errorf("protected Refresh stored %d preview rows", n)
			}
			if n := linkPasswordStoredFiles(t, dir); n != 0 {
				t.Errorf("protected Refresh stored %d images", n)
			}

			// the contrast: an unprotected link gets its (domain-card) preview stored
			m, err = Refresh(ctx, open, linkPasswordTarget)
			if err != nil || m.Empty() {
				t.Errorf("unprotected Refresh = %+v, %v; want a domain card", m, err)
			}
			if n := linkPasswordPreviewRows(t, open); n != 1 {
				t.Errorf("unprotected Refresh stored %d preview rows, want 1", n)
			}
		})

		t.Run("Capture", func(t *testing.T) {
			files := linkPasswordStoredFiles(t, dir)
			Capture(locked, linkPasswordTarget)
			if n := linkPasswordPreviewRows(t, locked); n != 0 {
				t.Errorf("protected Capture stored %d preview rows", n)
			}
			if n := linkPasswordStoredFiles(t, dir); n != files {
				t.Errorf("protected Capture stored images: %d -> %d", files, n)
			}
		})

		t.Run("CaptureLandingPage", func(t *testing.T) {
			page, err := service.Parse[*landingpage.LandingPage](ctx, []byte(`{"name":"Promo","template":"landing","configuration":{"headline":"Secret launch","subheadline":"Members only"}}`))
			if err != nil {
				t.Fatal(err)
			}
			files := linkPasswordStoredFiles(t, dir)
			CaptureLandingPage(ctx, locked, page)
			if n := linkPasswordPreviewRows(t, locked); n != 0 {
				t.Errorf("protected CaptureLandingPage stored %d preview rows", n)
			}
			if n := linkPasswordStoredFiles(t, dir); n != files {
				t.Errorf("protected CaptureLandingPage stored images: %d -> %d", files, n)
			}

			// the contrast: the same page on an unprotected link gets a card
			other := linkPasswordNewLink(t, false)
			CaptureLandingPage(ctx, other, page)
			if m, ok := Load(ctx, other); !ok || m.Title != "Secret launch" {
				t.Errorf("unprotected CaptureLandingPage: %+v, %v", m, ok)
			}
		})
	})
}
