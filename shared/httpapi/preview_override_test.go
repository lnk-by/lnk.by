package httpapi_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The editable link preview end to end: read the state, set custom text, upload an image, serve it to a
// crawler, refuse a non-creator member, reset, and remove the custom image with the link.
func TestEditableLinkPreview(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "link_preview", "link_preview_override",
		"total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@prev.test")
		org := createOrg(t, alice, "PrevCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@prev.test", "member")

		// an unresolvable target (.invalid): the fetch fails at once, so the background capture
		// renders a generated domain card
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://preview-test.invalid/page"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		require.Eventually(t, func() bool {
			return testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = $1`, key) == 1
		}, 10*time.Second, 50*time.Millisecond, "the background capture stores the automatic preview")

		path := "/shorturls/" + key + "/preview"
		status, st := do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, st["generated"])
		assert.Equal(t, "preview-test.invalid", st["effective"].(map[string]any)["title"])

		// a member who didn't create the link can read but not change it
		status, _ = do(t, http.MethodPut, path, bob, org, map[string]string{"title": "Bob's"})
		assert.Equal(t, http.StatusForbidden, status)

		// the creator sets a custom title; the generated card is redrawn with it
		card := filepath.Join(dir, "landingpages/images/previews/"+key+".jpg")
		before, err := os.ReadFile(card)
		require.NoError(t, err)
		status, st = do(t, http.MethodPut, path, alice, org, map[string]string{"title": "Custom headline", "description": "Custom text"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Custom headline", st["effective"].(map[string]any)["title"])
		assert.Equal(t, "preview-test.invalid", st["automatic"].(map[string]any)["title"])
		after, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, before, after, "the generated card is redrawn with the custom text")

		// upload a custom image
		img := image.NewRGBA(image.Rect(0, 0, 800, 420))
		for i := range img.Pix {
			img.Pix[i] = 0x80
		}
		img.Set(0, 0, color.Black)
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, img))
		status, st = doUpload(t, path+"/image", alice, org, "card.png", buf.Bytes())
		require.Equal(t, http.StatusOK, status)
		custom := st["custom"].(map[string]any)["image"].(string)
		assert.Contains(t, custom, "/landingpages/images/previews/"+key+"-custom.jpg?v=")
		assert.Equal(t, custom, st["effective"].(map[string]any)["image"])
		status, _ = doUpload(t, path+"/image", alice, org, "notes.txt", []byte("just text"))
		assert.Equal(t, http.StatusBadRequest, status)

		// a crawler gets the effective values
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
		req.Header.Set("User-Agent", "facebookexternalhit/1.1")
		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := noFollow.Do(req)
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, string(body), `property="og:title" content="Custom headline"`)
		assert.Contains(t, string(body), `property="og:description" content="Custom text"`)
		assert.Contains(t, string(body), `property="og:image" content="`+strings.Replace(srv.URL, "http://", "https://", 1)+"/landingpages/images/previews/"+key+"-custom.jpg?v=")

		// the batch read for the Links list serves the effective preview
		status, list := do(t, http.MethodGet, "/link-previews?keys="+key, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Custom headline", list[key].(map[string]any)["title"])

		// a refresh re-captures underneath; the custom values keep winning
		status, m := do(t, http.MethodPost, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Custom headline", m["title"])
		assert.Contains(t, m["image"], "-custom.jpg")

		// reset everything: the custom image file goes too
		status, st = do(t, http.MethodDelete, path, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "preview-test.invalid", st["effective"].(map[string]any)["title"])
		assert.Empty(t, st["custom"].(map[string]any)["image"])
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/"+key+"-custom.jpg"))
		assert.True(t, os.IsNotExist(err))

		// deleting the link removes both of its preview images
		status, _ = doUpload(t, path+"/image", alice, org, "card.png", buf.Bytes())
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodDelete, "/shorturls/"+key, alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		for _, f := range []string{key + ".jpg", key + "-custom.jpg"} {
			_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews", f))
			assert.Truef(t, os.IsNotExist(err), "%s is removed with the link", f)
		}
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = $1`, key))
	})
}
