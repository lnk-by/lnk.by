package landingpage

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
)

// halves is a w×h opaque image: its left half red, its right half blue.
func halves(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.NRGBA{255, 0, 0, 255}
			if x >= w/2 {
				c = color.NRGBA{0, 0, 255, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}))
	return buf.Bytes()
}

// withExif inserts an APP1 EXIF segment with the orientation and a fake GPS marker right after SOI.
func withExif(jpg []byte, orientation uint16) []byte {
	tiff := []byte("II*\x00")
	tiff = binary.LittleEndian.AppendUint32(tiff, 8)
	tiff = binary.LittleEndian.AppendUint16(tiff, 1) // one entry
	tiff = binary.LittleEndian.AppendUint16(tiff, 0x0112)
	tiff = binary.LittleEndian.AppendUint16(tiff, 3) // SHORT
	tiff = binary.LittleEndian.AppendUint32(tiff, 1)
	tiff = binary.LittleEndian.AppendUint16(tiff, orientation)
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)                   // value padding + next IFD = 0
	tiff = append(tiff, []byte("GPS 32.0853N 34.7818E")...) // stands in for a GPS IFD
	data := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1}
	seg = binary.BigEndian.AppendUint16(seg, uint16(len(data)+2))
	seg = append(seg, data...)
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func decode(t *testing.T, b []byte) (image.Image, string) {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(b))
	require.NoError(t, err)
	return img, format
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xc000 && g < 0x4000 && b < 0x4000
}

// A big photo taken sideways is turned upright, scaled to 2048 px and stored without its EXIF (GPS).
func TestShrinkBigJPEGWithOrientation(t *testing.T) {
	src := withExif(encodeJPEG(t, halves(3000, 1000), 95), 6) // stored sideways: rotate 90° clockwise to view
	require.Equal(t, 6, jpegOrientation(src))

	out, ext, err := ShrinkImage(".jpg", src)
	require.NoError(t, err)
	assert.Equal(t, ".jpg", ext)
	assert.Less(t, len(out), len(src))
	assert.NotContains(t, string(out), "Exif")
	assert.NotContains(t, string(out), "GPS")

	img, format := decode(t, out)
	assert.Equal(t, "jpeg", format)
	assert.Equal(t, image.Pt(682, 2048), img.Bounds().Size(), "upright (portrait) and at most 2048 px")
	assert.True(t, isRed(img.At(341, 100)), "the left (red) half is on top after turning clockwise")
	assert.False(t, isRed(img.At(341, 1948)))
}

// A big PNG with transparency stays a PNG, scaled down, its transparency kept.
func TestShrinkPNGWithAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3000, 2400))
	for y := range 2400 {
		for x := range 3000 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 200, uint8(x / 12)})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))

	out, ext, err := ShrinkImage(".png", buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, ".png", ext)
	got, format := decode(t, out)
	assert.Equal(t, "png", format)
	assert.Equal(t, image.Pt(2048, 1638), got.Bounds().Size())
	_, _, _, a := got.At(0, 0).RGBA()
	assert.Less(t, a, uint32(0x1000), "transparent where the source was")
}

// An opaque PNG photo becomes a JPEG; an opaque PNG graphic (flat colours) stays a PNG.
func TestShrinkOpaquePNG(t *testing.T) {
	photo := image.NewNRGBA(image.Rect(0, 0, 2500, 1500))
	for y := range 1500 {
		for x := range 2500 {
			photo.SetNRGBA(x, y, color.NRGBA{uint8(x * y), uint8(x ^ y), uint8(x + 3*y), 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, photo))
	_, ext, err := ShrinkImage(".png", buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, ".jpg", ext)

	buf.Reset()
	require.NoError(t, png.Encode(&buf, halves(2500, 1500)))
	out, ext, err := ShrinkImage(".png", buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, ".png", ext, "a graphic keeps its sharp edges")
	got, _ := decode(t, out)
	assert.Equal(t, image.Pt(2048, 1228), got.Bounds().Size())
}

// A small image that re-encoding wouldn't shrink is kept as uploaded — without its metadata.
func TestShrinkKeepsSmallImage(t *testing.T) {
	noise := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for i := range noise.Pix {
		noise.Pix[i] = uint8(i * 7919 % 251)
		if i%4 == 3 {
			noise.Pix[i] = 255
		}
	}
	small := encodeJPEG(t, noise, 40) // re-encoding at 85 would make it bigger
	out, ext, err := ShrinkImage(".jpeg", small)
	require.NoError(t, err)
	assert.Equal(t, ".jpeg", ext)
	assert.Equal(t, small, out, "never bigger: the original is kept")

	out, _, err = ShrinkImage(".jpeg", withExif(small, 1))
	require.NoError(t, err)
	assert.Equal(t, small, out, "kept, with the EXIF (GPS) removed")

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, halves(32, 32)))
	withText := insertPNGChunk(buf.Bytes(), "tEXt", []byte("Comment\x00secret"))
	out, ext, err = ShrinkImage(".png", withText)
	require.NoError(t, err)
	assert.Equal(t, ".png", ext)
	assert.NotContains(t, string(out), "secret")
	decode(t, out)
}

// An animated GIF is kept as it is (re-encoding would drop its animation); SVG is never touched.
func TestShrinkKeepsAnimatedGIFAndSVG(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	anim := &gif.GIF{Image: []*image.Paletted{image.NewPaletted(image.Rect(0, 0, 3000, 10), pal), image.NewPaletted(image.Rect(0, 0, 3000, 10), pal)}, Delay: []int{10, 10}}
	var buf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&buf, anim))
	out, ext, err := ShrinkImage(".gif", buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, ".gif", ext)
	assert.Equal(t, buf.Bytes(), out)

	buf.Reset()
	require.NoError(t, gif.Encode(&buf, image.NewPaletted(image.Rect(0, 0, 3000, 10), pal), nil))
	assert.Equal(t, 1, gifFrames(buf.Bytes()))
	out, _, err = ShrinkImage(".gif", buf.Bytes())
	require.NoError(t, err)
	got, _ := decode(t, out)
	assert.Equal(t, 2048, got.Bounds().Dx(), "a still GIF is scaled like any image")

	svg := []byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>")
	out, ext, err = ShrinkImage(".svg", svg)
	require.NoError(t, err)
	assert.Equal(t, ".svg", ext)
	assert.Equal(t, svg, out)
}

// A tiny WebP is kept (a JPEG/PNG of it would be bigger); a WebP is decoded with the pure-Go decoder.
func TestShrinkWebP(t *testing.T) {
	webp, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	require.NoError(t, err)
	out, ext, err := ShrinkImage(".webp", webp)
	require.NoError(t, err)
	assert.Equal(t, ".webp", ext)
	assert.Equal(t, webp, out)
}

// A file claiming absurd dimensions is refused from its header, before anything is decoded.
func TestShrinkRefusesDecompressionBomb(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))))
	bomb := buf.Bytes()
	// IHDR data starts at 16: width, height (big-endian); its CRC follows the 13 data bytes
	binary.BigEndian.PutUint32(bomb[16:], 100_000)
	binary.BigEndian.PutUint32(bomb[20:], 100_000)
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))

	_, _, err := ShrinkImage(".png", bomb)
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.ErrorContains(t, err, "100000×100000 pixels")

	_, _, err = ShrinkImage(".png", []byte("\x89PNG\r\n\x1a\nnot really"))
	assert.ErrorIs(t, err, service.ErrValidation)
}

// insertPNGChunk inserts a chunk right after IHDR.
func insertPNGChunk(b []byte, typ string, data []byte) []byte {
	const ihdrEnd = 8 + 12 + 13
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	chunk = append(chunk, typ...)
	chunk = append(chunk, data...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	out := append([]byte{}, b[:ihdrEnd]...)
	out = append(out, chunk...)
	return append(out, b[ihdrEnd:]...)
}
