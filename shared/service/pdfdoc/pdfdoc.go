// Package pdfdoc renders an uploaded PDF (a brochure) into what a page shows instead of the PDF itself:
// every page as JPEG images at a few widths, its text (for screen readers and search) and its link areas.
// It uses PDFium, Chrome's PDF engine, compiled to WebAssembly and run inside the Go process
// (github.com/klippa-app/go-pdfium, webassembly mode): pure Go, no cgo, no external program, so it runs
// the same on the standalone server and on AWS Lambda. See docs/BROCHURE.md.
//
// Only packages that render PDFs import this one (the API), so other binaries don't carry PDFium (~11 MB).
package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
)

// Widths are the image widths (px) each page is rendered at: phone, tablet / high-density phone, desktop.
var Widths = []int{480, 960, 1440}

const (
	// MaxPages bounds a document: rendering is ~0.5 s per page on one CPU, done while the upload waits.
	MaxPages = 60
	// maxPixelHeight caps a rendered image's height (JPEG can't exceed 65,535 px; an absurdly tall page is
	// rendered narrower instead).
	maxPixelHeight = 12000
	// jpegQuality balances text sharpness and size (~30–95 KB per phone-width page).
	jpegQuality = 80
	// renderTimeout bounds one document.
	renderTimeout = 3 * time.Minute
)

var (
	poolOnce sync.Once
	pool     pdfium.Pool
	poolErr  error
)

// getPool starts PDFium once per process (compiling its WebAssembly takes 3–4 s; with the compilation
// cache, ~0.1 s on later starts). The sandbox gets no file system: documents are passed as bytes.
func getPool() (pdfium.Pool, error) {
	poolOnce.Do(func() {
		rc := wazero.NewRuntimeConfigCompiler().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling)
		// Interrupting a render in progress (WithCloseOnContextDone) costs ~2.5× in speed; the render
		// timeout is checked between pages instead, and on Lambda the function timeout is the backstop.
		dir := os.Getenv("PDFIUM_CACHE_DIR")
		if dir == "" {
			dir = filepath.Join(os.TempDir(), "lnkby-pdfium-cache")
		}
		if cc, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
			rc = rc.WithCompilationCache(cc)
		} else {
			slog.Warn("PDFium compilation cache unavailable; every start compiles it again", "dir", dir, "error", err)
		}
		start := time.Now()
		pool, poolErr = webassembly.Init(webassembly.Config{
			MinIdle:       0,
			MaxIdle:       1,
			MaxTotal:      1,
			RuntimeConfig: rc,
			FSConfig:      wazero.NewFSConfig(), // no host file system inside the sandbox
		})
		if poolErr == nil {
			slog.Info("PDFium started", "took", time.Since(start).Round(time.Millisecond))
		}
	})
	return pool, poolErr
}

// renderMu renders one document at a time: one PDFium instance, so concurrent uploads queue (memory stays
// ~250 MB whatever the document).
var renderMu sync.Mutex

// Render renders every page of a PDF (at most MaxPages). A file that isn't a readable PDF, or one that
// needs a password, is a validation error.
func Render(ctx context.Context, pdf []byte) ([]landingpage.RenderedPage, error) {
	if !bytes.HasPrefix(bytes.TrimLeft(pdf[:min(len(pdf), 1024)], "\x00\t\r\n \xef\xbb\xbf"), []byte("%PDF-")) {
		return nil, fmt.Errorf("%w: the file is not a PDF", service.ErrValidation)
	}
	p, err := getPool()
	if err != nil {
		return nil, fmt.Errorf("starting the PDF renderer: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	renderMu.Lock()
	defer renderMu.Unlock()

	inst, err := p.GetInstanceWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("starting the PDF renderer: %w", err)
	}
	defer func() { _ = inst.Close() }()

	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &pdf})
	if err != nil {
		if errors.Is(err, pdfiumerrors.ErrPassword) {
			return nil, fmt.Errorf("%w: the PDF is password-protected; upload a copy without a password", service.ErrValidation)
		}
		return nil, fmt.Errorf("%w: the PDF can't be read (%v)", service.ErrValidation, err)
	}
	defer func() { _, _ = inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document}) }()

	pc, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, fmt.Errorf("%w: the PDF can't be read (%v)", service.ErrValidation, err)
	}
	if pc.PageCount == 0 {
		return nil, fmt.Errorf("%w: the PDF has no pages", service.ErrValidation)
	}
	if pc.PageCount > MaxPages {
		return nil, fmt.Errorf("%w: the PDF has %d pages; at most %d are supported", service.ErrValidation, pc.PageCount, MaxPages)
	}
	pages := make([]landingpage.RenderedPage, pc.PageCount)
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("%w: the PDF took too long to render", service.ErrValidation)
		}
		if pages[i], err = renderPage(inst, doc.Document, i); err != nil {
			return nil, fmt.Errorf("rendering page %d: %w", i+1, err)
		}
	}
	return pages, nil
}

func renderPage(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, idx int) (landingpage.RenderedPage, error) {
	page := requests.Page{ByIndex: &requests.PageByIndex{Document: doc, Index: idx}}
	var out landingpage.RenderedPage
	sz, err := inst.GetPageSize(&requests.GetPageSize{Page: page})
	if err != nil {
		return out, err
	}
	out.WidthPt, out.HeightPt = sz.Width, sz.Height
	if txt, err := inst.GetPageText(&requests.GetPageText{Page: page}); err == nil {
		out.Text = txt.Text
	}
	out.Links = links(inst, doc, page, sz.Width, sz.Height)

	out.Images = map[int][]byte{}
	for _, nominal := range Widths {
		w := nominal
		if sz.Width > 0 && float64(w)*sz.Height/sz.Width > maxPixelHeight {
			w = max(1, int(maxPixelHeight*sz.Width/sz.Height)) // a very tall page: narrower, not taller than the cap
		}
		r, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{
			Page:        page,
			Width:       w,
			Height:      maxPixelHeight, // fit to the width
			RenderFlags: enums.FPDF_RENDER_FLAG_ANNOT,
		})
		if err != nil {
			return out, err
		}
		var buf bytes.Buffer
		err = jpeg.Encode(&buf, r.Result.RenderedImage, &jpeg.Options{Quality: jpegQuality})
		r.Cleanup()
		if err != nil {
			return out, err
		}
		out.Images[nominal] = buf.Bytes() // by its nominal width: the file names and srcset use it
	}
	return out, nil
}

// links reads the page's link annotations that open a web address (in-document "go to page" links are
// skipped), with their areas in percent of the page (top-left origin) for an overlay on the image.
func links(inst pdfium.Pdfium, doc references.FPDF_DOCUMENT, page requests.Page, w, h float64) []landingpage.DocLink {
	if w <= 0 || h <= 0 {
		return nil
	}
	var out []landingpage.DocLink
	pos := 0
	for range 500 { // a page with more links than this is not a brochure
		e, err := inst.FPDFLink_Enumerate(&requests.FPDFLink_Enumerate{Page: page, StartPos: pos})
		if err != nil || e.Link == nil {
			return out
		}
		r, rerr := inst.FPDFLink_GetAnnotRect(&requests.FPDFLink_GetAnnotRect{Link: *e.Link})
		a, aerr := inst.FPDFLink_GetAction(&requests.FPDFLink_GetAction{Link: *e.Link})
		if rerr == nil && r.Rect != nil && aerr == nil && a.Action != nil {
			if u, err := inst.FPDFAction_GetURIPath(&requests.FPDFAction_GetURIPath{Document: doc, Action: *a.Action}); err == nil && u.URIPath != nil {
				if href, ok := landingpage.SafeDocHref(*u.URIPath); ok {
					out = append(out, landingpage.DocLink{
						X:    float64(r.Rect.Left) / w * 100,
						Y:    (h - float64(r.Rect.Top)) / h * 100,
						W:    float64(r.Rect.Right-r.Rect.Left) / w * 100,
						H:    float64(r.Rect.Top-r.Rect.Bottom) / h * 100,
						Href: href,
					})
				}
			}
		}
		if e.NextStartPos == nil {
			return out
		}
		pos = *e.NextStartPos
	}
	return out
}
