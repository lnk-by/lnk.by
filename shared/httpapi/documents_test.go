package httpapi_test

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/pdfdoc"
	testdb "github.com/lnk.by/shared/test/db"
)

// tinyPDF builds a valid PDF of n A5 pages, each with a line of text; the first page also has a web link
// and a javascript: link (which must be dropped).
func tinyPDF(n int) []byte {
	var objs []string
	kids := ""
	// 1: catalog, 2: pages, 3: font, then per page: page, content (+ annotations on page 1)
	next := 4
	var pageObjs []string
	for i := range n {
		pageID, contentID := next, next+1
		next += 2
		annots := ""
		var extra []string
		if i == 0 {
			annots = fmt.Sprintf(" /Annots [%d 0 R %d 0 R]", next, next+1)
			extra = append(extra,
				fmt.Sprintf("%d 0 obj\n<< /Type /Annot /Subtype /Link /Rect [42 500 210 530] /Border [0 0 0] /A << /S /URI /URI (https://museum.example/tickets) >> >>\nendobj\n", next),
				fmt.Sprintf("%d 0 obj\n<< /Type /Annot /Subtype /Link /Rect [42 400 210 430] /Border [0 0 0] /A << /S /URI /URI (javascript:alert(1)) >> >>\nendobj\n", next+1))
			next += 2
		}
		stream := fmt.Sprintf("BT /F1 24 Tf 42 520 Td (Brochure page %d) Tj ET", i+1)
		pageObjs = append(pageObjs,
			fmt.Sprintf("%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 420 595] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R%s >>\nendobj\n", pageID, contentID, annots),
			fmt.Sprintf("%d 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", contentID, len(stream), stream))
		pageObjs = append(pageObjs, extra...)
		kids += fmt.Sprintf(" %d 0 R", pageID)
	}
	objs = append(objs,
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		fmt.Sprintf("2 0 obj\n<< /Type /Pages /Kids [%s ] /Count %d >>\nendobj\n", kids, n),
		"3 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n")
	objs = append(objs, pageObjs...)

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := map[int]int{}
	for _, o := range objs {
		var id int
		_, _ = fmt.Sscanf(o, "%d", &id)
		offsets[id] = b.Len()
		b.WriteString(o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", next)
	for id := 1; id < next; id++ {
		fmt.Fprintf(&b, "%010d 00000 n \n", offsets[id])
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", next, xref)
	return b.Bytes()
}

// A brochure's PDF is rendered into page images at every width, with its text and safe links, stored with
// the PDF, counted as one upload, shown by the brochure layout, and released with its files when no page
// uses it any more (docs/BROCHURE.md).
func TestUploadDocument(t *testing.T) {
	if testing.Short() {
		t.Skip("starts PDFium")
	}
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))

	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "upload", "landingpage", "shorturl"}, func() {
		alice := login(t, "alice@brochure.test")
		org := createOrg(t, alice, "BrochureCorp")

		status, body := doUpload(t, "/documents", alice, org, "not-a.pdf", []byte("hello, world"))
		assert.Equal(t, http.StatusBadRequest, status, body)

		pdf := tinyPDF(2)
		// ref=download: keep the PDF (cleaned up) for the download button
		status, body = doUpload(t, "/documents?ref=download", alice, org, `C:\Users\me\Museum Guide.PDF`, pdf)
		require.Equal(t, http.StatusCreated, status, body)
		assert.EqualValues(t, 2, body["pages"])
		doc := landingpage.ParseDocument(body["document"])
		require.NotNil(t, doc, body["document"])
		assert.Equal(t, "Museum Guide.PDF", doc.Name)
		assert.Equal(t, pdfdoc.Widths, doc.Widths)
		require.Len(t, doc.Pages, 2)
		assert.Contains(t, doc.Pages[1].Text, "Brochure page 2")
		require.Len(t, doc.Pages[0].Links, 1, "the javascript: link is dropped")
		l := doc.Pages[0].Links[0]
		assert.Equal(t, "https://museum.example/tickets", l.Href)
		assert.InDelta(t, 10, l.X, 0.1) // 42/420
		assert.InDelta(t, 100*(595-530)/595.0, l.Y, 0.1)

		assert.False(t, doc.NoDownload)
		total := int64(0)
		for i := range 2 {
			for _, w := range pdfdoc.Widths {
				b, err := os.ReadFile(filepath.Join(dir, doc.Base, fmt.Sprintf("p%d-%d.jpg", i+1, w)))
				require.NoError(t, err)
				cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
				require.NoError(t, err)
				assert.Equal(t, w, cfg.Width)
				assert.InDelta(t, w*595/420, cfg.Height, 2)
				total += int64(len(b))
			}
		}
		stored, err := os.ReadFile(filepath.Join(dir, doc.Base, "document.pdf"))
		require.NoError(t, err)
		assert.LessOrEqual(t, len(stored), len(pdf), "never bigger than the upload")
		assert.True(t, bytes.HasPrefix(stored, []byte("%PDF-")))
		total += int64(len(stored))
		assert.Equal(t, int(total), testdb.ScanInt(t, `SELECT bytes FROM upload WHERE organization_id = $1 AND kind = 'document'`, org))

		// the brochure layout shows it
		page := &landingpage.LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "brochure",
			Configuration: landingpage.Config{"title": "Guide", "document": body["document"], "downloadLabel": "Download", "pdfDownload": "on"}}
		html, err := landingpage.Generate(page)
		require.NoError(t, err)
		assert.Contains(t, html, doc.Base+"p1-480.jpg 480w, "+doc.Base+"p1-960.jpg 960w")
		assert.Contains(t, html, `href="https://museum.example/tickets"`)
		assert.NotContains(t, html, "javascript:")
		assert.Contains(t, html, `href="`+doc.Base+`document.pdf" download="Museum Guide.PDF"`)
		assert.Contains(t, html, "Brochure page 2")
		assert.Equal(t, 2, strings.Count(html, `<figure class="page"`))
		assert.Equal(t, doc.Base+"p1-1440.jpg", doc.FirstPageImage())

		// no page refers to it: once past the grace, its files go and it stops counting
		testdb.ScanInt(t, `WITH u AS (UPDATE upload SET created_at = now() - interval '2 days' RETURNING 1) SELECT count(*) FROM u`)
		landingpage.ReleaseUnusedImages(t.Context(), uuid.FromStringOrNil(org))
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE organization_id = $1`, org))
		_, err = os.Stat(filepath.Join(dir, doc.Base, "document.pdf"))
		assert.True(t, os.IsNotExist(err), "the PDF is deleted")
		_, err = os.Stat(filepath.Join(dir, doc.Base, "p2-1440.jpg"))
		assert.True(t, os.IsNotExist(err), "the page images are deleted")
	})
}

// Without ref=download (the brochure's default) only the page images are stored: no PDF, no download
// button, and the quota counts the images alone.
func TestUploadDocumentWithoutPDF(t *testing.T) {
	if testing.Short() {
		t.Skip("starts PDFium")
	}
	dir := t.TempDir()
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(dir)))

	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "upload", "landingpage", "shorturl"}, func() {
		alice := login(t, "alice@nopdf.test")
		org := createOrg(t, alice, "NoPDFCorp")
		pdf := tinyPDF(1)
		status, body := doUpload(t, "/documents", alice, org, "guide.pdf", pdf)
		require.Equal(t, http.StatusCreated, status, body)
		doc := landingpage.ParseDocument(body["document"])
		require.NotNil(t, doc)
		assert.True(t, doc.NoDownload)
		_, err := os.Stat(filepath.Join(dir, doc.Base, "document.pdf"))
		assert.True(t, os.IsNotExist(err), "the PDF is not kept")

		var images int64
		for _, w := range pdfdoc.Widths {
			fi, err := os.Stat(filepath.Join(dir, doc.Base, fmt.Sprintf("p1-%d.jpg", w)))
			require.NoError(t, err)
			images += fi.Size()
		}
		assert.Equal(t, int(images), testdb.ScanInt(t, `SELECT bytes FROM upload WHERE organization_id = $1 AND kind = 'document'`, org))

		html, err := landingpage.Generate(&landingpage.LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "brochure",
			Configuration: landingpage.Config{"title": "Guide", "document": body["document"], "downloadLabel": "Download", "pdfDownload": "on"}})
		require.NoError(t, err)
		assert.Contains(t, html, doc.Base+"p1-480.jpg")
		assert.NotContains(t, html, "document.pdf")
	})
}

// A hand-edited document can't point a page's images outside the platform's document folders, and its
// links keep only safe schemes.
func TestParseDocumentRejectsForeignBase(t *testing.T) {
	assert.Nil(t, landingpage.ParseDocument(`{"base":"https://evil.example/","widths":[480],"pages":[{"w":1,"h":1}]}`))
	assert.Nil(t, landingpage.ParseDocument(`{"base":"/landingpages/images/../../","widths":[480],"pages":[{"w":1,"h":1}]}`))
	assert.Nil(t, landingpage.ParseDocument("not json"))
	for in, ok := range map[string]bool{"https://a.example/x": true, "mailto:a@b.c": true, "tel:+1555": true,
		"javascript:alert(1)": false, "data:text/html,x": false, "https:///nohost": false, "/relative": false} {
		_, got := landingpage.SafeDocHref(in)
		assert.Equal(t, ok, got, in)
	}
}

// A brochure's PDF goes direct to S3 like an image (purpose "document"): declared, PUT to the presigned
// staging key, completed → rendered and stored; and through the generic multipart fallback.
func TestDirectUploadDocument(t *testing.T) {
	if testing.Short() {
		t.Skip("starts PDFium")
	}
	ds := newDirectStore(t)
	defer landingpage.SetStore(landingpage.SetStore(ds))

	tables := []string{"customer", "organization", "membership", "platform_role", "landingpage", "upload", "upload_pending"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@directdoc.test")
		org := createOrg(t, alice, "DirectDocCorp")
		pdf := tinyPDF(3)

		status, up := do(t, http.MethodPost, "/uploads", alice, org, map[string]any{
			"purpose": "document", "ref": "download", "filename": "guide.pdf", "size": len(pdf), "contentType": "application/pdf"})
		require.Equal(t, http.StatusCreated, status, "%v", up)
		require.Equal(t, true, up["direct"])
		require.Equal(t, http.StatusOK, putTo(t, up, pdf))
		status, res := do(t, http.MethodPost, "/uploads/"+up["id"].(string)+"/complete", alice, org, nil)
		require.Equal(t, http.StatusCreated, status, "%v", res)
		assert.EqualValues(t, 3, res["pages"])
		doc := landingpage.ParseDocument(res["document"])
		require.NotNil(t, doc)
		assert.Equal(t, "guide.pdf", doc.Name)
		_, err := os.Stat(filepath.Join(ds.dir, doc.Base, "p3-1440.jpg"))
		assert.NoError(t, err)
		_, err = os.Stat(filepath.Join(ds.dir, doc.Base, "document.pdf"))
		assert.NoError(t, err, "ref travels from the declaration to /complete: the PDF is kept")
		assert.Equal(t, 0, testdb.ScanInt(t, `SELECT count(*) FROM upload_pending`))

		status, res = doUpload(t, "/uploads/file?purpose=document", alice, org, "again.pdf", pdf)
		require.Equal(t, http.StatusCreated, status, "%v", res)
		assert.NotNil(t, landingpage.ParseDocument(res["document"]))
		assert.Equal(t, 2, testdb.ScanInt(t, `SELECT count(*) FROM upload WHERE organization_id = $1 AND kind = 'document'`, org))

		status, _ = doUpload(t, "/uploads/file?purpose=document", alice, org, "fake.pdf", []byte("not a pdf"))
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
