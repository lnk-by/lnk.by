package transform

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/lnk.by/shared/service/notify/internal/samples"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplateUnknownAndPrelude(t *testing.T) {
	assert.Empty(t, Template("whatsapp"))
	assert.Empty(t, Template("prelude"), "the prelude is not a preset")
	assert.NotEmpty(t, Template("slack"))
}

func TestCompileTooLong(t *testing.T) {
	err := Validate(". as $x | " + strings.Repeat(" ", MaxSourceLength) + "$x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "longer than")
}

func TestRunErrors(t *testing.T) {
	ctx := context.Background()
	ev := samples.Event("link.created")

	_, err := Run(ctx, `.`, []byte(`{not json`), Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not JSON")

	_, err = Run(ctx, `{`, ev, Vars{})
	assert.Error(t, err, "a program that does not compile")

	_, err = Run(ctx, `halt`, ev, Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "halted without output")

	_, err = Run(ctx, `"bye" | halt_error`, ev, Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "transform failed")

	_, err = Run(ctx, `nan`, ev, Vars{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not JSON")
}

// The compile cache is bounded: compiling more distinct programs than it holds still works.
func TestCompileCacheBound(t *testing.T) {
	for i := 0; i < 1005; i++ {
		_, err := Compile(`{i: ` + strconv.Itoa(i) + `}`)
		require.NoError(t, err)
	}
	out, err := Run(context.Background(), `{i: 7}`, samples.Event("link.created"), Vars{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"i":7}`, string(out))
}
