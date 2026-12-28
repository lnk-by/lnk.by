package landingpage

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service"
)

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 bytes", 900: "900 bytes", 350 << 10: "350 KB", 1536 << 10: "1.5 MB", 22 * MB: "22 MB", 1 << 30: "1.0 GB",
	} {
		assert.Equal(t, want, FormatBytes(n), n)
	}
	assert.Equal(t, "100 MB", formatMB(100))
	assert.Equal(t, "1 GB", formatMB(1024))
	assert.Equal(t, "1.5 GB", formatMB(1536))
}

func TestCheckFileSize(t *testing.T) {
	assert.NoError(t, CheckFileSize(10*MB, 10))
	err := CheckFileSize(22*MB, 10)
	assert.ErrorIs(t, err, service.ErrTooLarge)
	assert.ErrorContains(t, err, "this file is 22 MB; your plan allows 10 MB per file")
	assert.Equal(t, 100, EffectiveMaxUploadMB(-1), "no limit means the platform ceiling")
	assert.Equal(t, 100, EffectiveMaxUploadMB(500))
	assert.Equal(t, 25, EffectiveMaxUploadMB(25))
}
