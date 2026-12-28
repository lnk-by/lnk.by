package landingpage

import (
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// In the editor's preview the brochure's document area is marked for click / drag-and-drop uploads and the
// placeholder says so; the published page carries neither.
func TestBrochureEditingMarksDocumentArea(t *testing.T) {
	p := &LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "brochure", Configuration: Config{"title": "Guide"}}
	editing, err := GenerateEditing(p, "")
	require.NoError(t, err)
	assert.Contains(t, editing, `data-doc-field="document"`)
	assert.Contains(t, editing, "Click to upload a PDF, or drop one here.")

	published, err := Generate(p)
	require.NoError(t, err)
	assert.NotContains(t, published, "data-doc-field")
	assert.Contains(t, published, "Upload a PDF to show it here.")

}

// The download button needs pdfDownload "on", a label, and the PDF itself: a document stored without it
// (noDownload) has nothing to download.
func TestBrochureDownloadButton(t *testing.T) {
	base := "/landingpages/images/" + uuid.Must(uuid.NewV4()).String() + "/doc-" + uuid.Must(uuid.NewV4()).String() + "/"
	doc := func(noDownload bool) string {
		nd := ""
		if noDownload {
			nd = `,"noDownload":true`
		}
		return `{"base":"` + base + `","name":"guide.pdf","bytes":1000` + nd + `,"widths":[480,960,1440],"pages":[{"w":595,"h":842}]}`
	}
	for _, tc := range []struct {
		name        string
		cfg         Config
		hasDownload bool
	}{
		{"kept, no setting", Config{"document": doc(false), "downloadLabel": "Get it"}, false},
		{"kept, on", Config{"document": doc(false), "downloadLabel": "Get it", "pdfDownload": "on"}, true},
		{"kept, off", Config{"document": doc(false), "downloadLabel": "Get it", "pdfDownload": "off"}, false},
		{"not kept, on", Config{"document": doc(true), "downloadLabel": "Get it", "pdfDownload": "on"}, false},
		{"kept, no label", Config{"document": doc(false), "pdfDownload": "on"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg["title"] = "Guide"
			html, err := Generate(&LandingPage{ID: uuid.Must(uuid.NewV4()), Template: "brochure", Configuration: tc.cfg})
			require.NoError(t, err)
			assert.Contains(t, html, base+"p1-480.jpg")
			assert.Equal(t, tc.hasDownload, strings.Contains(html, base+"document.pdf"))
		})
	}
}
