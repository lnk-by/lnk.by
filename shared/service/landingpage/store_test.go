package landingpage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileStore(t *testing.T) {
	ctx := context.Background()
	fs := NewFileStore(t.TempDir())

	// string round-trip
	require.NoError(t, fs.PutString(ctx, "landingpages/conf/a.json", `{"x":1}`))
	s, err := fs.GetString(ctx, "landingpages/conf/a.json")
	require.NoError(t, err)
	assert.Equal(t, `{"x":1}`, s)

	// bytes round-trip (nested dirs created on the fly)
	require.NoError(t, fs.PutBytes(ctx, "landingpages/images/org/i.png", []byte{1, 2, 3}, "image/png"))
	b, err := fs.GetBytes(ctx, "landingpages/images/org/i.png")
	require.NoError(t, err)
	assert.Equal(t, []byte{1, 2, 3}, b)

	// list by extension, keys are slash-separated and relative to the base
	require.NoError(t, fs.PutString(ctx, "landingpages/conf/b.json", `{}`))
	keys, err := fs.List(ctx, "landingpages/conf", "json")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"landingpages/conf/a.json", "landingpages/conf/b.json"}, keys)

	// listing an absent prefix is empty, not an error
	keys, err = fs.List(ctx, "landingpages/none", "json")
	require.NoError(t, err)
	assert.Empty(t, keys)

	// delete; deleting a missing key is a no-op
	require.NoError(t, fs.Delete(ctx, "landingpages/conf/a.json"))
	_, err = fs.GetString(ctx, "landingpages/conf/a.json")
	assert.Error(t, err)
	require.NoError(t, fs.Delete(ctx, "landingpages/conf/a.json"))
}
