package httpapi_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/preview"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The editable link preview end to end: read the state, set custom text, upload an image, serve it to a
// crawler, refuse a non-creator member, reset, and remove the custom image with the link.
func TestEditableLinkPreview(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	tables := []string{"customer", "organization", "membership", "platform_role", "sealed_context", "shorturl", "link_preview", "link_preview_override", "click_event"}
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

var previewOverrideTables = []string{"customer", "organization", "membership", "platform_role", "sealed_context", "landingpage", "shorturl",
	"link_preview", "link_preview_override", "click_event"}

// previewOverrideLink creates a plain link (unresolvable target → a generated card) and waits for its
// background capture, returning the key.
func previewOverrideLink(t *testing.T, token, org string) string {
	t.Helper()
	status, su := do(t, http.MethodPost, "/shorturls", token, org, map[string]string{"target": "https://preview-test.invalid/x"})
	require.Equal(t, http.StatusCreated, status)
	key := su["key"].(string)
	require.Eventually(t, func() bool {
		return testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = $1`, key) == 1
	}, 10*time.Second, 50*time.Millisecond)
	return key
}

func previewPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 400, 210))))
	return buf.Bytes()
}

// crawlerPage fetches /go/<key> as a messenger crawler and returns the status and HTML.
func crawlerPage(t *testing.T, key string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
	require.NoError(t, err)
	req.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// Who may read and change a link's preview: any member reads; only the creator or an org admin changes
// (PUT, DELETE, image upload); another org sees nothing, and a non-member can't act in the org at all.
func TestLinkPreviewOverridePermissions(t *testing.T) {
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(t.TempDir())))
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@prevperm.test")
		org := createOrg(t, alice, "PermCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@prevperm.test", "member")
		carol := joinOrg(t, alice, org, "carol@prevperm.test", "admin")
		dave := login(t, "dave@prevperm.test")
		daveOrg := createOrg(t, dave, "OtherCorp")

		key := previewOverrideLink(t, alice, org)
		path := "/shorturls/" + key + "/preview"
		img := previewPNG(t)

		// a member who isn't the creator: reads, but can't change, reset or upload
		status, _ := do(t, http.MethodGet, path, bob, org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPut, path, bob, org, map[string]string{"title": "Bob's"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, path, bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = doUpload(t, path+"/image", bob, org, "card.png", img)
		assert.Equal(t, http.StatusForbidden, status)

		// another org's user, in their own org: the link doesn't exist for them
		for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			status, _ = do(t, m, path, dave, daveOrg, map[string]string{"title": "Dave's"})
			assert.Equalf(t, http.StatusNotFound, status, "%s from another org", m)
		}
		status, _ = doUpload(t, path+"/image", dave, daveOrg, "card.png", img)
		assert.Equal(t, http.StatusNotFound, status)
		// ... and naming the link's org doesn't help: not a member
		status, _ = do(t, http.MethodPut, path, dave, org, map[string]string{"title": "Dave's"})
		assert.Equal(t, http.StatusForbidden, status)

		// nothing above changed the preview
		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = $1`, key))

		// an org admin who didn't create the link may change, upload and reset it
		status, st := do(t, http.MethodPut, path, carol, org, map[string]string{"title": "Carol's"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Carol's", st["custom"].(map[string]any)["title"])
		status, _ = doUpload(t, path+"/image", carol, org, "card.png", img)
		assert.Equal(t, http.StatusOK, status)
		status, st = do(t, http.MethodDelete, path, carol, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"title": "", "description": "", "image": ""}, st["custom"])

		// an unknown link
		status, _ = do(t, http.MethodGet, "/shorturls/nosuchkey/preview", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

// Bad input to PUT and to the image upload is a 400 and stores nothing.
func TestLinkPreviewOverrideValidation(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@prevval.test")
		org := createOrg(t, alice, "ValCorp")
		key := previewOverrideLink(t, alice, org)
		path := "/shorturls/" + key + "/preview"

		for name, body := range map[string]any{
			"not an object":     "just a string",
			"title too long":    map[string]string{"title": strings.Repeat("t", preview.MaxTitleRunes+1)},
			"description long":  map[string]string{"description": strings.Repeat("d", preview.MaxDescriptionRunes+1)},
			"foreign image url": map[string]string{"image": "https://evil.example/x.png"},
		} {
			status, _ := do(t, http.MethodPut, path, alice, org, body)
			assert.Equalf(t, http.StatusBadRequest, status, "PUT %s", name)
		}

		for name, data := range map[string][]byte{
			"empty file":   {},
			"not an image": []byte("%PDF-1.4 not a picture"),
			"corrupt gif":  append([]byte("GIF89a"), bytes.Repeat([]byte{0xff}, 64)...),
		} {
			status, _ := doUpload(t, path+"/image", alice, org, "upload.png", data)
			assert.Equalf(t, http.StatusBadRequest, status, "upload %s", name)
		}
		// above the plan's per-file limit (Free: 10 MB): 413
		status, body := doUpload(t, path+"/image", alice, org, "upload.png", append(previewPNG(t), make([]byte, 11*landingpage.MB)...))
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.Contains(t, body["error"], "your plan allows 10 MB per file")

		// a multipart body without the "file" field
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("other", "x"))
		require.NoError(t, w.Close())
		req, err := http.NewRequest(http.MethodPost, srv.URL+path+"/image", &buf)
		require.NoError(t, err)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

		assert.Zero(t, testdb.ScanInt(t, `SELECT count(*) FROM link_preview_override WHERE key = $1`, key))
		_, err = os.Stat(filepath.Join(dir, "landingpages/images/previews/"+key+"-custom.jpg"))
		assert.True(t, os.IsNotExist(err))
	})
}

// A link whose captured preview came from the target's own Open Graph tags (a re-hosted og:image, not
// our card): crawlers get the owner's values over the fetched ones, field by field, while people are
// still redirected; the fetched image isn't redrawn on a text change.
func TestLinkPreviewOverrideServedOverFetchedOG(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@prevog.test")
		org := createOrg(t, alice, "OGCorp")
		key := previewOverrideLink(t, alice, org)
		path := "/shorturls/" + key + "/preview"
		host := strings.Replace(srv.URL, "http://", "https://", 1)

		// what a capture of a page with og:title/description/image stores (the og:image re-hosted)
		fetchedImage := filepath.Join(dir, "landingpages/images/previews/"+key+".jpg")
		require.NoError(t, os.WriteFile(fetchedImage, []byte("re-hosted og:image"), 0o600))
		require.NoError(t, preview.Store(context.Background(), key, preview.Meta{
			Title: "Fetched OG title", Description: "Fetched OG description", Image: "/landingpages/images/previews/" + key + ".jpg"}))

		status, html := crawlerPage(t, key)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, html, `property="og:title" content="Fetched OG title"`)

		status, st := do(t, http.MethodPut, path, alice, org, map[string]string{"title": "Owner headline"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, st["generated"])
		data, err := os.ReadFile(fetchedImage)
		require.NoError(t, err)
		assert.Equal(t, "re-hosted og:image", string(data), "a re-hosted og:image is not redrawn")

		status, html = crawlerPage(t, key)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, html, `property="og:title" content="Owner headline"`)
		assert.NotContains(t, html, "Fetched OG title")
		assert.Contains(t, html, `property="og:description" content="Fetched OG description"`, "an unset field falls through")
		assert.Contains(t, html, `property="og:image" content="`+host+"/landingpages/images/previews/"+key+".jpg?v=")

		status, _ = doUpload(t, path+"/image", alice, org, "card.png", previewPNG(t))
		require.Equal(t, http.StatusOK, status)
		status, html = crawlerPage(t, key)
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, html, `property="og:image" content="`+host+"/landingpages/images/previews/"+key+"-custom.jpg?v=")
		assert.Contains(t, html, `property="og:title" content="Owner headline"`, "the upload keeps the custom title")

		// a person still gets the redirect, not the card
		assert.Equal(t, "https://preview-test.invalid/x", redirectLocation(t, key))
	})
}

// A landing-page link's generated card is redrawn from the page (not a fetch of the target) when the
// owner changes the custom text, and drawn with that text.
func TestLinkPreviewOverrideLandingPageRedraw(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@prevlp.test")
		org := createOrg(t, alice, "LPPrevCorp")
		status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Promo", "template": "landing", "configuration": map[string]any{"headline": "Page headline"}})
		require.Equal(t, http.StatusCreated, status)
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"landingPageId": page["id"].(string)})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		require.Eventually(t, func() bool {
			return testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = $1`, key) == 1
		}, 10*time.Second, 50*time.Millisecond)

		card := filepath.Join(dir, "landingpages/images/previews/"+key+".jpg")
		before, err := os.ReadFile(card)
		require.NoError(t, err)
		status, st := do(t, http.MethodPut, "/shorturls/"+key+"/preview", alice, org, map[string]string{"title": "Owner headline"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, st["generated"])
		assert.Equal(t, "Owner headline", st["effective"].(map[string]any)["title"])
		assert.NotEqual(t, "Owner headline", st["automatic"].(map[string]any)["title"], "the captured title stays the page's")
		after, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, before, after, "the landing-page card is redrawn with the custom title")
	})
}

// A custom-text change and a reset redraw a generated card locally, from the stored capture: they
// succeed with the target unreachable (an unresolvable host; a loopback test server is refused as a
// target) and the captured title stays as it was. The no-request side is covered in the preview package
// (TestRedrawWithoutFetch, with a closed server).
func TestLinkPreviewOverrideRedrawTargetDown(t *testing.T) {
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))
	target := "https://preview-down.invalid/gone"
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@prevdown.test")
		org := createOrg(t, alice, "DownCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": target})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		require.Eventually(t, func() bool {
			return testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = $1`, key) == 1
		}, 10*time.Second, 50*time.Millisecond)
		path := "/shorturls/" + key + "/preview"
		card := filepath.Join(dir, "landingpages/images/previews/"+key+".jpg")
		_, st := do(t, http.MethodGet, path, alice, org, nil)
		automatic := st["automatic"].(map[string]any)["title"]
		before, err := os.ReadFile(card)
		require.NoError(t, err)

		status, st = do(t, http.MethodPut, path, alice, org, map[string]string{"title": "Still here"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Still here", st["effective"].(map[string]any)["title"])
		custom, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.NotEqual(t, before, custom, "the card is redrawn with the custom title")

		status, st = do(t, http.MethodDelete, path, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, automatic, st["effective"].(map[string]any)["title"])
		reset, err := os.ReadFile(card)
		require.NoError(t, err)
		assert.Equal(t, before, reset, "the reset redraws the captured card as it was")
	})
}
