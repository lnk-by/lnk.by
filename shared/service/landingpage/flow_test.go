package landingpage

import (
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFlowScript: every published page carries the exit-tracking script (with its id and the short-link
// bases); the editor's preview doesn't.
func TestFlowScript(t *testing.T) {
	t.Setenv("SHORT_URL_BASE", "https://302.ws/")
	for _, tpl := range Templates {
		p := &LandingPage{ID: uuid.Must(uuid.NewV4()), Template: tpl.Name, Configuration: map[string]any{}}
		for k, v := range tpl.Defaults {
			p.Configuration[k] = v
		}
		html, err := Generate(p)
		require.NoError(t, err, tpl.Name)
		i := strings.Index(html, "window.lnkFlow = (")
		require.Positive(t, i, tpl.Name)
		assert.Less(t, i, strings.LastIndex(html, "</body>"), "%s: before </body>", tpl.Name)
		assert.Contains(t, html, `"`+p.ID.String()+`"`, tpl.Name)
		assert.Contains(t, html, `["https://302.ws"]`, tpl.Name)
		assert.Contains(t, html, "/exit", tpl.Name)

		edit, err := GenerateEditing(p, "")
		require.NoError(t, err, tpl.Name)
		assert.NotContains(t, edit, "window.lnkFlow = (", tpl.Name)
	}
}
