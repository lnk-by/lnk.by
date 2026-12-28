package httpapi_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// directStore is a file store that takes direct uploads like S3 does: PresignPut hands out a URL of a local
// "bucket" server that accepts one PUT of exactly the declared size and type (as the signed Content-Length
// and Content-Type make S3 do) and writes it under the store's directory.
type directStore struct {
	landingpage.Store
	dir      string
	bucket   *httptest.Server
	enforce  atomic.Bool // refuse a body of another size/type (S3 does; off to test the server-side check)
	presigns atomic.Int32
}

func newDirectStore(t *testing.T) *directStore {
	t.Helper()
	dir := t.TempDir()
	s := &directStore{Store: landingpage.NewFileStore(dir), dir: dir}
	s.enforce.Store(true)
	s.bucket = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size, _ := strconv.ParseInt(r.URL.Query().Get("size"), 10, 64)
		if r.Method != http.MethodPut {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if s.enforce.Load() && (r.ContentLength != size || r.Header.Get("Content-Type") != r.URL.Query().Get("ct")) {
			http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.PutBytes(r.Context(), strings.TrimPrefix(r.URL.Path, "/"), body, ""); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.bucket.Close)
	return s
}

func (s *directStore) PresignPut(_ context.Context, key string, size int64, contentType string, _ time.Duration) (string, map[string]string, error) {
	s.presigns.Add(1)
	q := url.Values{"size": {strconv.FormatInt(size, 10)}, "ct": {contentType}}
	return s.bucket.URL + "/" + key + "?" + q.Encode(), map[string]string{"Content-Type": contentType}, nil
}

func (s *directStore) Size(_ context.Context, key string) (int64, bool, error) {
	fi, err := os.Stat(filepath.Join(s.dir, filepath.FromSlash(key)))
	if os.IsNotExist(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return fi.Size(), true, nil
}

// putTo PUTs body to a presigned upload as a browser would (Content-Length from the body).
func putTo(t *testing.T, up map[string]any, body []byte) int {
	t.Helper()
	req, err := http.NewRequest(up["method"].(string), up["url"].(string), bytes.NewReader(body))
	require.NoError(t, err)
	for k, v := range up["headers"].(map[string]any) {
		req.Header.Set(k, v.(string))
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

func sqlExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

// Direct uploads (docs/UPLOADS.md, "Direct uploads (S3)"): the browser declares a file, PUTs it to a
// presigned URL and completes it; the API processes it like a posted file. Once, by the same organization,
// before it expires; the staged file is removed.
func TestDirectUploads(t *testing.T) {
	ds := newDirectStore(t)
	defer landingpage.SetStore(landingpage.SetStore(ds))

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "upload", "upload_pending"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@direct.test")
		org := createOrg(t, alice, "DirectCorp")
		bob := login(t, "bob@direct.test")
		bobOrg := createOrg(t, bob, "BobCorp")
		img := noisePNG(t, 64, 64)
		declare := func(token, orgID string, size int) (int, map[string]any) {
			return do(t, http.MethodPost, "/uploads", token, orgID, map[string]any{
				"purpose": "image", "filename": "C:\\photos\\noise.png", "size": size, "contentType": "image/png"})
		}
		staged := func() []string {
			files, _ := filepath.Glob(filepath.Join(ds.dir, "uploads/staging/*/*"))
			return files
		}

		// declare → presigned PUT to a private staging key
		status, up := declare(alice, org, len(img))
		require.Equal(t, http.StatusCreated, status, "%v", up)
		assert.Equal(t, true, up["direct"])
		assert.Equal(t, "PUT", up["method"])
		assert.Contains(t, up["url"], "/uploads/staging/"+org+"/"+up["id"].(string))
		assert.Equal(t, map[string]any{"Content-Type": "image/png"}, up["headers"])
		id := up["id"].(string)
		complete := "/uploads/" + id + "/complete"

		// completing before the file is there: 409, still pending
		status, _ = do(t, http.MethodPost, complete, alice, org, nil)
		assert.Equal(t, http.StatusConflict, status)

		// the "bucket" refuses a body other than the declared one (signed Content-Length)
		assert.Equal(t, http.StatusForbidden, putTo(t, up, append(img, 0)))
		require.Equal(t, http.StatusOK, putTo(t, up, img))

		// another organization can't complete it
		status, _ = do(t, http.MethodPost, complete, bob, bobOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// complete → processed like POST /images; the staged file is gone and the image counts
		status, res := do(t, http.MethodPost, complete, alice, org, nil)
		require.Equal(t, http.StatusCreated, status, "%v", res)
		path := res["path"].(string)
		assert.True(t, strings.HasPrefix(path, "/landingpages/images/"+org+"/"), path)
		assert.True(t, strings.HasSuffix(path, ".png"), "the declared file name's extension is kept: %s", path)
		_, err := os.Stat(filepath.Join(ds.dir, filepath.FromSlash(strings.TrimPrefix(path, "/"))))
		assert.NoError(t, err)
		assert.Empty(t, staged(), "the staged file is deleted")
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE organization_id = $1`, org))
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload_pending`))

		// twice: 404
		status, _ = do(t, http.MethodPost, complete, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/uploads/not-a-uuid/complete", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// limits up front: the plan's per-file limit (Free: 10 MB) → 413 before anything is presigned
		before := ds.presigns.Load()
		status, body := declare(alice, org, 11*landingpage.MB)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.Contains(t, body["error"], "your plan allows 10 MB per file")
		assert.Equal(t, before, ds.presigns.Load())
		status, _ = do(t, http.MethodPost, "/uploads", alice, org, map[string]any{"purpose": "nope", "size": 10})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/uploads", alice, org, map[string]any{"purpose": "image", "size": 0})
		assert.Equal(t, http.StatusBadRequest, status)

		// a file of another size than declared (were the URL not to enforce it) is refused and ends the upload
		ds.enforce.Store(false)
		status, up = declare(alice, org, len(img))
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, http.StatusOK, putTo(t, up, append(img, 1, 2, 3)))
		status, body = do(t, http.MethodPost, "/uploads/"+up["id"].(string)+"/complete", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, body["error"], "declared")
		assert.Empty(t, staged())
		ds.enforce.Store(true)

		// expired: refused and dropped
		status, up = declare(alice, org, len(img))
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, http.StatusOK, putTo(t, up, img))
		sqlExec(t, `UPDATE upload_pending SET expires_at = now() - interval '1 minute'`)
		status, body = do(t, http.MethodPost, "/uploads/"+up["id"].(string)+"/complete", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, body["error"], "expired")
		assert.Empty(t, staged())
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload_pending`))

		// the periodic sweep ends uploads that expired without being completed, with their staged files
		status, up = declare(alice, org, len(img))
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, http.StatusOK, putTo(t, up, img))
		status, up2 := declare(alice, org, len(img))
		require.Equal(t, http.StatusCreated, status)
		sqlExec(t, `UPDATE upload_pending SET expires_at = now() - interval '1 minute' WHERE id = $1`, up["id"])
		n, err := landingpage.SweepStagedUploads(context.Background(), 100)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		assert.Empty(t, staged())
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM upload_pending WHERE id = $1`, up2["id"]), "an unexpired upload stays")
	})
}

// With a filesystem store (the standalone server) there are no direct uploads: POST /uploads says so and
// the file is posted to POST /uploads/file, processed by the same purpose.
func TestUploadsWithoutDirect(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "upload", "upload_pending"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@nodirect.test")
		org := createOrg(t, alice, "NoDirectCorp")
		img := noisePNG(t, 32, 32)

		status, up := do(t, http.MethodPost, "/uploads", alice, org, map[string]any{"purpose": "image", "filename": "a.png", "size": len(img), "contentType": "image/png"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"direct": false}, up)
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload_pending`))

		status, res := doUpload(t, "/uploads/file?purpose=image", alice, org, "a.png", img)
		require.Equal(t, http.StatusCreated, status, "%v", res)
		assert.True(t, strings.HasPrefix(res["path"].(string), "/landingpages/images/"+org+"/"))

		status, _ = doUpload(t, "/uploads/file?purpose=nope", alice, org, "a.png", img)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = doUpload(t, "/uploads/file?purpose=image", alice, "", "a.png", img)
		assert.Equal(t, http.StatusForbidden, status, "an active organization is required")

		// completing is for direct uploads only
		status, _ = do(t, http.MethodPost, fmt.Sprintf("/uploads/%s/complete", "00000000-0000-0000-0000-000000000001"), alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// A link's custom preview image goes through the same direct upload (purpose "preview", ref = the link): only
// its creator or an organization admin may start it, and completing it answers the link's preview state.
func TestDirectUploadPreviewImage(t *testing.T) {
	ds := newDirectStore(t)
	defer landingpage.SetStore(landingpage.SetStore(ds))

	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "link_preview", "link_preview_override", "click_event", "upload", "upload_pending"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@dprev.test")
		org := createOrg(t, alice, "DPrevCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@dprev.test", "member")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://preview-test.invalid/direct"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		img := noisePNG(t, 120, 63)
		declare := func(token string) (int, map[string]any) {
			return do(t, http.MethodPost, "/uploads", token, org, map[string]any{
				"purpose": "preview", "ref": key, "filename": "card.png", "size": len(img), "contentType": "image/png"})
		}
		status, _ = declare(bob)
		assert.Equal(t, http.StatusForbidden, status, "a member who didn't create the link")
		status, _ = do(t, http.MethodPost, "/uploads", alice, org, map[string]any{"purpose": "preview", "ref": "nope", "size": 10})
		assert.Equal(t, http.StatusNotFound, status)

		status, up := declare(alice)
		require.Equal(t, http.StatusCreated, status, "%v", up)
		require.Equal(t, http.StatusOK, putTo(t, up, img))
		status, st := do(t, http.MethodPost, "/uploads/"+up["id"].(string)+"/complete", alice, org, nil)
		require.Equal(t, http.StatusOK, status, "%v", st)
		assert.Contains(t, st["custom"].(map[string]any)["image"], "/landingpages/images/previews/"+key+"-custom.jpg?v=")

		// the multipart fallback takes the same purpose
		status, st = doUpload(t, "/uploads/file?purpose=preview&ref="+key, alice, org, "card.png", img)
		require.Equal(t, http.StatusOK, status, "%v", st)
		status, _ = doUpload(t, "/uploads/file?purpose=preview&ref="+key, bob, org, "card.png", img)
		assert.Equal(t, http.StatusForbidden, status)
	})
}
