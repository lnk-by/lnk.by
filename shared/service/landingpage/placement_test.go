package landingpage

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseFile(t *testing.T) {
	const id = "2b7e1c4d-5a6f-4e3d-8c9b-0a1b2c3d4e5f"
	for _, f := range []string{id + ".html", id + ".he.html", id + ".pt-br.html", id + ".zh-Hant.html"} {
		got, ok := ParseFile(f)
		assert.True(t, ok, f)
		assert.Equal(t, id, got.String(), f)
	}
	for _, f := range []string{"", id, id + ".htm", id + ".json", "x.html", "../" + id + ".html", id + "/x.html",
		id + "..html", id + ".he.he.html.x", "2B7E1C4D-5A6F-4E3D-8C9B-0A1B2C3D4E5F.html"} {
		_, ok := ParseFile(f)
		assert.False(t, ok, f)
	}
}
