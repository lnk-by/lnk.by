package landingpage

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lnk.by/shared/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pngBytes is the 8-byte PNG signature, enough for http.DetectContentType to sniff image/png.
var pngBytes = []byte("\x89PNG\r\n\x1a\n")

func TestSaveImage(t *testing.T) {
	fake := newFakeStore()
	defer SetStore(SetStore(fake)) // swap in the fake, restore the previous store afterwards

	ctx := context.Background()
	org := service.UUID()

	path, err := SaveImage(ctx, org, "logo.PNG", pngBytes)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(path, "/landingpages/images/"+org.String()+"/"), "path was %q", path)
	assert.True(t, strings.HasSuffix(path, ".png"))
	assert.Contains(t, fake.data, strings.TrimPrefix(path, "/"))

	// SVG is trusted by extension (it sniffs as text), not content
	svgPath, err := SaveImage(ctx, org, "icon.svg", []byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(svgPath, ".svg"))

	// rejections
	_, err = SaveImage(ctx, org, "evil.exe", pngBytes)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = SaveImage(ctx, org, "empty.png", nil)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = SaveImage(ctx, org, "fake.png", []byte("this is plainly not an image at all"))
	assert.ErrorIs(t, err, service.ErrValidation)
}

// A background preview capture writes via SavePreviewImage with whatever store is configured. In tests
// / CI that's the default s3Store with an uninitialised client, whose PutBytes panics. SavePreviewImage
// must turn that into an error, never a panic, or the capture goroutine crashes the whole process.
func TestSavePreviewImagePanicSafe(t *testing.T) {
	defer SetStore(SetStore(s3Store{})) // uninitialised S3 client → PutBytes panics
	path, err := SavePreviewImage(context.Background(), "somekey", []byte("not-really-a-jpeg"))
	require.Error(t, err)
	assert.Empty(t, path)
}

// The custom preview image is written via the configured store like the captured one: a store error
// or panic becomes an error, never a crash; delete is panic-safe too.
func TestCustomPreviewImageStore(t *testing.T) {
	ctx := context.Background()
	fake := newFakeStore()
	withStore(t, fake)
	path, err := SaveCustomPreviewImage(ctx, "k1", []byte("jpeg"))
	require.NoError(t, err)
	assert.Equal(t, "/landingpages/images/previews/k1-custom.jpg", path)
	assert.Contains(t, fake.data, "landingpages/images/previews/k1-custom.jpg")
	require.NoError(t, DeleteCustomPreviewImage(ctx, "k1"))
	assert.NotContains(t, fake.data, "landingpages/images/previews/k1-custom.jpg")

	fake.putErr = errors.New("disk full")
	path, err = SaveCustomPreviewImage(ctx, "k1", []byte("jpeg"))
	assert.ErrorContains(t, err, "disk full")
	assert.Empty(t, path)

	SetStore(s3Store{}) // uninitialised S3 client → panics; restored by withStore's cleanup
	path, err = SaveCustomPreviewImage(ctx, "k1", []byte("jpeg"))
	require.Error(t, err)
	assert.Empty(t, path)
	assert.Error(t, DeleteCustomPreviewImage(ctx, "k1"))
}
