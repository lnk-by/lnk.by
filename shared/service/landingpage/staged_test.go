package landingpage

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanContentType(t *testing.T) {
	assert.Equal(t, "image/png", CleanContentType("image/png"))
	assert.Equal(t, "application/pdf", CleanContentType(" Application/PDF; charset=x"))
	assert.Equal(t, "image/svg+xml", CleanContentType("image/svg+xml"))
	for _, bad := range []string{"", "png", "image/png\r\nX-Evil: 1", "a/b/c", "image/ png"} {
		assert.Equal(t, "application/octet-stream", CleanContentType(bad), bad)
	}
}

func TestCleanFilename(t *testing.T) {
	assert.Equal(t, "photo.jpg", CleanFilename(`C:\Users\me\photo.jpg`))
	assert.Equal(t, "photo.jpg", CleanFilename("../../photo.jpg"))
	assert.Equal(t, "file", CleanFilename(""))
	long := CleanFilename(strings.Repeat("a", 300) + ".pdf")
	assert.Len(t, long, 255)
	assert.True(t, strings.HasSuffix(long, ".pdf"))
}

func TestDirectUploadsOnlyWithDirectStore(t *testing.T) {
	defer SetStore(SetStore(NewFileStore(t.TempDir())))
	assert.False(t, DirectUploads())
	SetStore(s3Store{})
	assert.True(t, DirectUploads(), "the S3 store takes direct uploads")
}
