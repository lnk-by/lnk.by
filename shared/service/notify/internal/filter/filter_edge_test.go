package filter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchErrors(t *testing.T) {
	ctx := context.Background()
	_, err := Match(ctx, `data.page.name == "x"`, []byte(`[1,2]`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a JSON object")

	ok, err := Match(ctx, `data.page.name ==`, []byte(form))
	assert.Error(t, err, "a filter that does not compile never matches")
	assert.False(t, ok)

	ok, err = Match(ctx, "   ", []byte(`not even json`))
	assert.NoError(t, err)
	assert.True(t, ok, "a blank filter matches everything without looking at the event")
}

func TestCompileCaches(t *testing.T) {
	a, err := Compile(`event.type == "x"`)
	require.NoError(t, err)
	b, err := Compile(`  event.type == "x"  `)
	require.NoError(t, err)
	assert.Same(t, a, b, "the same (trimmed) filter compiles once")
}
