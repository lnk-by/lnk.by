package shorturl

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQRRefs(t *testing.T) {
	assert.Equal(t, "spring-flyer-2", slugRef("  Spring flyer #2 "))
	assert.Equal(t, "", slugRef("###"))
	assert.Len(t, slugRef("a very long name that goes on and on and on"), 28)
	for _, ok := range []string{"qr", "flyer-2", "a", "0123456789abcdef0123456789abcdef"} {
		assert.True(t, ValidQRRef(ok), ok)
	}
	for _, bad := range []string{"", "-x", "Flyer", "a b", "x'y", "0123456789abcdef0123456789abcdef0"} {
		assert.False(t, ValidQRRef(bad), bad)
	}
}
