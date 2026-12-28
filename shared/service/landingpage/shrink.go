package landingpage

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // register the GIF decoder
	"image/jpeg"
	"image/png"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register the WebP decoder

	"github.com/lnk.by/shared/service"
)

// Shrinking uploaded images (docs/UPLOADS.md, "Image sizing"): a 20 MB phone photo shown in a half-inch
// circle is stored at a sensible size instead.
const (
	// MaxImageSide is the longest side of a stored raster image: sharp on a 2× (retina) screen up to
	// 1024 CSS px wide, far more than a page avatar, logo or photo needs.
	MaxImageSide = 2048
	// MaxImagePixels refuses an image whose decoded size would be absurd (a "decompression bomb": a
	// small file that decodes to gigabytes). 50 MP covers the largest ordinary phone and camera photos.
	MaxImagePixels = 50_000_000
	// imageJPEGQuality is the quality of a re-encoded photo.
	imageJPEGQuality = 85
)

// CheckImageDimensions reads only an image's header and refuses one that can't be read or has more
// than MaxImagePixels pixels. Returns the format name (jpeg, png, gif, webp).
func CheckImageDimensions(content []byte) (string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil {
		return "", fmt.Errorf("%w: the image can't be read (use JPEG, PNG, GIF or WebP)", service.ErrValidation)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > MaxImagePixels {
		return "", fmt.Errorf("%w: the image is %d×%d pixels; at most %d megapixels are accepted",
			service.ErrValidation, cfg.Width, cfg.Height, MaxImagePixels/1_000_000)
	}
	return format, nil
}

// DecodeImage decodes an uploaded raster image after checking its dimensions, turned upright by its
// EXIF orientation (JPEG).
func DecodeImage(content []byte) (image.Image, string, error) {
	format, err := CheckImageDimensions(content)
	if err != nil {
		return nil, "", err
	}
	img, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, "", fmt.Errorf("%w: the image can't be read (use JPEG, PNG, GIF or WebP)", service.ErrValidation)
	}
	if format == "jpeg" {
		img = orient(img, jpegOrientation(content))
	}
	return img, format, nil
}

// ShrinkImage prepares an uploaded image for storage and returns the bytes to store and their extension:
//   - SVG and animated GIF are kept as they are;
//   - other raster images are turned upright (EXIF orientation), scaled down to MaxImageSide and
//     re-encoded without metadata: JPEG for photos, PNG for images with transparency (and for graphics
//     where JPEG saves less than half);
//   - when that saves nothing and the image needed neither scaling nor turning, the original is kept,
//     with its metadata (EXIF incl. GPS position, text chunks) removed.
func ShrinkImage(ext string, content []byte) ([]byte, string, error) {
	if ext == ".svg" {
		return content, ext, nil
	}
	format, err := CheckImageDimensions(content)
	if err != nil {
		return nil, "", err
	}
	if format == "gif" && gifFrames(content) > 1 {
		return content, ext, nil // animated: re-encoding would keep only the first frame
	}
	img, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return nil, "", fmt.Errorf("%w: the image can't be read (use JPEG, PNG, GIF or WebP)", service.ErrValidation)
	}
	scaled := false
	if b := img.Bounds(); b.Dx() > MaxImageSide || b.Dy() > MaxImageSide {
		img = scaleDown(img, MaxImageSide)
		scaled = true
	}
	orientation := 1
	if format == "jpeg" { // turned after scaling: fewer pixels to move
		orientation = jpegOrientation(content)
		img = orient(img, orientation)
	}
	out, outExt, err := encodeImage(img, format == "jpeg")
	if err != nil {
		return nil, "", err
	}
	if !scaled && orientation == 1 && len(out) >= len(content) {
		if kept, ok := stripMetadata(format, content); ok {
			return kept, ext, nil
		}
	}
	return out, outExt, nil
}

// encodeImage encodes an image without metadata: PNG when it has transparency; JPEG for a photo (a JPEG
// source); otherwise both, and JPEG only when it is at most half the PNG (photos), so that logos and
// screenshots keep their sharp edges.
func encodeImage(img image.Image, photo bool) ([]byte, string, error) {
	var jpg bytes.Buffer
	if !hasAlpha(img) {
		if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: imageJPEGQuality}); err != nil {
			return nil, "", fmt.Errorf("failed to encode the image: %w", err)
		}
		if photo {
			return jpg.Bytes(), ".jpg", nil
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return nil, "", fmt.Errorf("failed to encode the image: %w", err)
	}
	if jpg.Len() > 0 && jpg.Len()*2 <= pngBuf.Len() {
		return jpg.Bytes(), ".jpg", nil
	}
	return pngBuf.Bytes(), ".png", nil
}

// hasAlpha reports whether any pixel is not fully opaque.
func hasAlpha(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return !o.Opaque()
	}
	return true
}

// scaleDown scales an image so its longest side is maxSide.
func scaleDown(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := maxSide, max(1, h*maxSide/w)
	if h > w {
		nw, nh = max(1, w*maxSide/h), maxSide
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	return dst
}

// orient turns an image upright by its EXIF orientation (1..8; 1 = already upright).
func orient(src image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	s := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(s, s.Bounds(), src, b.Min, draw.Src)
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	d := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch o {
			case 2: // mirrored
				sx, sy = w-1-x, y
			case 3: // upside down
				sx, sy = w-1-x, h-1-y
			case 4: // mirrored upside down
				sx, sy = x, h-1-y
			case 5: // transposed
				sx, sy = y, x
			case 6: // rotate 90° clockwise to view
				sx, sy = y, h-1-x
			case 7: // transversed
				sx, sy = w-1-y, h-1-x
			case 8: // rotate 90° counter-clockwise to view
				sx, sy = w-1-y, x
			}
			copy(d.Pix[y*d.Stride+x*4:y*d.Stride+x*4+4], s.Pix[sy*s.Stride+sx*4:sy*s.Stride+sx*4+4])
		}
	}
	return d
}

// jpegSegments calls f for every marker segment of a JPEG before its image data and returns where the
// image data (SOS) starts, or -1 when the file is malformed.
func jpegSegments(b []byte, f func(marker byte, start, end int)) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return -1
	}
	p := 2
	for p+4 <= len(b) {
		if b[p] != 0xFF {
			return -1
		}
		m := b[p+1]
		switch m {
		case 0xFF: // fill byte
			p++
			continue
		case 0xDA: // start of scan
			return p
		}
		n := int(binary.BigEndian.Uint16(b[p+2:]))
		end := p + 2 + n
		if n < 2 || end > len(b) {
			return -1
		}
		f(m, p, end)
		p = end
	}
	return -1
}

// jpegOrientation reads the EXIF orientation of a JPEG (1 when it has none).
func jpegOrientation(b []byte) int {
	o := 1
	jpegSegments(b, func(m byte, start, end int) {
		data := b[start+4 : end]
		if m != 0xE1 || len(data) < 14 || !bytes.HasPrefix(data, []byte("Exif\x00\x00")) {
			return
		}
		if v := tiffOrientation(data[6:]); v != 0 {
			o = v
		}
	})
	return o
}

// tiffOrientation finds tag 0x0112 (Orientation) in the first IFD of an EXIF TIFF block (0 = none).
func tiffOrientation(t []byte) int {
	var bo binary.ByteOrder
	switch {
	case bytes.HasPrefix(t, []byte("II*\x00")):
		bo = binary.LittleEndian
	case bytes.HasPrefix(t, []byte("MM\x00*")):
		bo = binary.BigEndian
	default:
		return 0
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 0
	}
	n := int(bo.Uint16(t[ifd:]))
	for i := range n {
		e := ifd + 2 + i*12
		if e+12 > len(t) {
			return 0
		}
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 { // SHORT
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
		}
	}
	return 0
}

// stripMetadata removes the metadata of an image kept as uploaded: a JPEG's EXIF/XMP (APP1), IPTC
// (APP13) and comments; a PNG's eXIf, text and time chunks. A GIF carries no such metadata. A WebP with
// EXIF/XMP is not kept (ok = false: the re-encoded image is used instead).
func stripMetadata(format string, b []byte) ([]byte, bool) {
	switch format {
	case "jpeg":
		out := append(make([]byte, 0, len(b)), b[:2]...)
		sos := jpegSegments(b, func(m byte, start, end int) {
			if m != 0xE1 && m != 0xED && m != 0xFE {
				out = append(out, b[start:end]...)
			}
		})
		if sos < 0 {
			return nil, false
		}
		return append(out, b[sos:]...), true
	case "png":
		return stripPNG(b)
	case "gif":
		return b, true
	case "webp":
		return b, !webpHasMetadata(b)
	}
	return nil, false
}

// stripPNG drops a PNG's eXIf, tEXt, zTXt, iTXt and tIME chunks.
func stripPNG(b []byte) ([]byte, bool) {
	const sig = "\x89PNG\r\n\x1a\n"
	if !bytes.HasPrefix(b, []byte(sig)) {
		return nil, false
	}
	out := append(make([]byte, 0, len(b)), sig...)
	for p := len(sig); p < len(b); {
		if p+12 > len(b) {
			return nil, false
		}
		n := int(binary.BigEndian.Uint32(b[p:]))
		end := p + 12 + n
		if n < 0 || end > len(b) {
			return nil, false
		}
		switch string(b[p+4 : p+8]) {
		case "eXIf", "tEXt", "zTXt", "iTXt", "tIME":
		default:
			out = append(out, b[p:end]...)
		}
		p = end
	}
	return out, true
}

// webpHasMetadata reports whether a WebP has an EXIF or XMP chunk (or is malformed).
func webpHasMetadata(b []byte) bool {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return true
	}
	for p := 12; p+8 <= len(b); {
		id := string(b[p : p+4])
		if id == "EXIF" || id == "XMP " {
			return true
		}
		n := int(binary.LittleEndian.Uint32(b[p+4:]))
		p += 8 + n + n%2
	}
	return false
}

// gifFrames counts a GIF's frames, stopping at 2 (enough to tell an animation).
func gifFrames(b []byte) int {
	if len(b) < 13 {
		return 0
	}
	p := 13
	if b[10]&0x80 != 0 { // global color table
		p += 3 << (int(b[10]&7) + 1)
	}
	frames := 0
	for p < len(b) {
		switch b[p] {
		case 0x2C: // image descriptor
			frames++
			if frames > 1 || p+10 > len(b) {
				return frames
			}
			flags := b[p+9]
			p += 10
			if flags&0x80 != 0 { // local color table
				p += 3 << (int(flags&7) + 1)
			}
			p = skipGIFSubBlocks(b, p+1) // after the LZW minimum code size
		case 0x21: // extension: introducer, label, sub-blocks
			p = skipGIFSubBlocks(b, p+2)
		default: // trailer (0x3B) or garbage
			return frames
		}
	}
	return frames
}

func skipGIFSubBlocks(b []byte, p int) int {
	for p < len(b) {
		n := int(b[p])
		p++
		if n == 0 {
			return p
		}
		p += n
	}
	return p
}
