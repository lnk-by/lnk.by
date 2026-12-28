package landingpage

import (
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
