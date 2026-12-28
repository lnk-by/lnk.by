package httpapi_test

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// noisePNG is a w×h PNG of random pixels with transparency: it does not compress, and stays a PNG when
// an upload is shrunk, so its stored size is about w*h*4 bytes.
func noisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(1, 2))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256))})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

// Uploads count against the organization's storage: the per-file limit and the quota of its plan are
// enforced with a clear 413, the usage is shown, and a deleted page's images stop counting
// (docs/UPLOADS.md).
func TestUploadLimits(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "upload"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@upl.test")
		org := createOrg(t, alice, "UplCorp")
		root := login(t, "root@test.io")
		storage := "/organizations/" + org + "/storage"

		status, u := do(t, http.MethodGet, storage, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"usedBytes": float64(0), "storageMb": float64(100), "maxUploadMb": float64(10)}, u, "Free: 10 MB per file, 100 MB")

		// an upload counts its stored size
		img := noisePNG(t, 400, 400)
		status, body := doUpload(t, "/images", alice, org, "noise.png", img)
		require.Equal(t, http.StatusCreated, status)
		first := body["path"].(string)
		stored, err := os.Stat(filepath.Join(dir, first))
		require.NoError(t, err)
		_, u = do(t, http.MethodGet, storage, alice, org, nil)
		assert.Equal(t, float64(stored.Size()), u["usedBytes"])

		// a file above the plan's per-file limit is refused before it is stored
		status, body = doUpload(t, "/images", alice, org, "big.png", append(noisePNG(t, 8, 8), make([]byte, 11*landingpage.MB)...))
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.Contains(t, body["error"], "your plan allows 10 MB per file")

		// a full storage refuses the next file
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"storageMb": 1})
		require.Equal(t, http.StatusOK, status)
		status, body = doUpload(t, "/images", alice, org, "noise2.png", img)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.Contains(t, body["error"], "storage full")
		assert.Contains(t, body["error"], "of 1 MB used")
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE organization_id = $1`, org))

		// the per-file limit can't go above the platform ceiling
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxUploadMb": 101})
		assert.Equal(t, http.StatusBadRequest, status)

		// a page shows the image; deleting the page frees it (once it is older than the editor's grace)
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "P", "template": "landing", "configuration": map[string]any{"image": first}})
		require.Equal(t, http.StatusCreated, status)
		require.Equal(t, 1, testdb.ScanInt(t, `WITH u AS (UPDATE upload SET created_at = now() - interval '2 days' RETURNING 1) SELECT count(*) FROM u`))
		status, _ = do(t, http.MethodPut, "/landingpages/"+page["id"].(string), alice, org, map[string]any{"name": "P2", "template": "landing", "configuration": map[string]any{"image": first}})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM upload`), "still shown by the page")

		// an image uploaded just now and not saved in a page yet is kept
		status, body = doUpload(t, "/images", alice, org, "young.png", noisePNG(t, 8, 8))
		require.Equal(t, http.StatusCreated, status)
		young := body["path"].(string)

		status, _ = do(t, http.MethodDelete, "/landingpages/"+page["id"].(string), alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE store_key = $1`, strings.TrimPrefix(first, "/")))
		_, err = os.Stat(filepath.Join(dir, first))
		assert.True(t, os.IsNotExist(err), "the file is deleted")
		assert.Equal(t, 1, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE store_key = $1`, strings.TrimPrefix(young, "/")))

		// deleting the organization deletes its files
		status, _ = do(t, http.MethodDelete, "/organizations/"+org, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM upload`))
		_, err = os.Stat(filepath.Join(dir, young))
		assert.True(t, os.IsNotExist(err), "the file is deleted with its organization")
	})
}

// A large photo is stored shrunk: at most 2048 px, re-encoded as JPEG, counted at its stored size.
func TestUploadShrinksImage(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))

	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "upload"}, func() {
		alice := login(t, "alice@shrink.test")
		org := createOrg(t, alice, "ShrinkCorp")

		photo := image.NewRGBA(image.Rect(0, 0, 4000, 3000))
		for i := range photo.Pix { // a gradient with some grain
			x, y := i/4%4000, i/16000
			photo.Pix[i] = uint8(x/16 + y/12 + i*31%17)
		}
		var buf bytes.Buffer
		require.NoError(t, jpeg.Encode(&buf, photo, &jpeg.Options{Quality: 95}))

		status, body := doUpload(t, "/images", alice, org, "photo.jpeg", buf.Bytes())
		require.Equal(t, http.StatusCreated, status)
		path := body["path"].(string)
		assert.True(t, strings.HasSuffix(path, ".jpg"), path)
		stored, err := os.ReadFile(filepath.Join(dir, path))
		require.NoError(t, err)
		assert.Less(t, len(stored), buf.Len())
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(stored))
		require.NoError(t, err)
		assert.Equal(t, 2048, cfg.Width)
		assert.Equal(t, 1536, cfg.Height)
		assert.Equal(t, len(stored), testdb.ScanInt(t, `SELECT bytes FROM upload WHERE organization_id = $1`, org))
	})
}
