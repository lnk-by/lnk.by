package preview

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/gif"  // register GIF decoder
	_ "image/png"  // register PNG decoder
	"io"
	"net/http"
	"net/url"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register WebP decoder (common for og:image today)

	"github.com/lnk.by/shared/service/landingpage"
)

const (
	maxImageBytes = 10 << 20 // cap the download
	maxDim        = 1200     // longest side after resize — within every messenger's bounds
	jpegQuality   = 82
	targetBytes   = 300_000 // WhatsApp won't render a preview image much bigger; re-encode lower if over
)

// Rehost downloads a target's og:image, resizes it to a messenger-safe JPEG (≤1200px, <300 KB) and
// stores it under our own images prefix, returning the root-relative URL. On any failure (undecodable
// format like SVG/ICO, unreachable, blocked) it returns "" and the caller keeps the original URL.
// This fixes oversized / hotlink-protected / WebP images that some messengers won't render.
func Rehost(ctx context.Context, key, imgURL string) string {
	data, err := fetchImage(ctx, imgURL)
	if err != nil {
		return ""
	}
	jpg, err := resizeToJPEG(data)
	if err != nil {
		return ""
	}
	path, err := landingpage.SavePreviewImage(ctx, key, jpg)
	if err != nil {
		return ""
	}
	return path
}

func fetchImage(ctx context.Context, imgURL string) ([]byte, error) {
	u, err := url.Parse(imgURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("unsupported image URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imgURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", crawlerFetchUA)
	resp, err := httpClient().Do(req) // SSRF-safe (shared with the page fetch)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("image status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxImageBytes))
}

// resizeToJPEG decodes a raster image (JPEG/PNG/GIF/WebP), scales it so the longest side is ≤ maxDim
// (never upscaling), and re-encodes as JPEG — dropping to a lower quality if it's still over target.
func resizeToJPEG(data []byte) ([]byte, error) {
	src, _, err := landingpage.DecodeImage(data) // refuses a decompression bomb; turned upright (EXIF)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if w > maxDim || h > maxDim {
		if w >= h {
			nw, nh = maxDim, h*maxDim/w
		} else {
			nw, nh = w*maxDim/h, maxDim
		}
	}
	out := src
	if nw != w || nh != h {
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
		out = dst
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return nil, err
	}
	if buf.Len() > targetBytes { // a dense photo at ≤1200px — one lower-quality pass to stay under the cap
		buf.Reset()
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 60}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
