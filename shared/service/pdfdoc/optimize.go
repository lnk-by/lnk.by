package pdfdoc

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// optimizeTimeout bounds the clean-up of one PDF; a PDF that takes longer is kept as uploaded.
const optimizeTimeout = 20 * time.Second

// Optimize makes a PDF smaller without changing how it looks (docs/BROCHURE.md, "PDF size"): pdfcpu drops
// duplicate fonts, images and page contents and unused objects, and packs objects into compressed object
// streams. It neither resamples images nor compresses streams the PDF stored uncompressed, so a scanned PDF
// barely shrinks. It answers the original when the result is not smaller or anything goes wrong (a PDF
// pdfcpu can't read, a timeout): the upload never fails because of it.
func Optimize(ctx context.Context, pdf []byte) []byte {
	ctx, cancel := context.WithTimeout(ctx, optimizeTimeout)
	defer cancel()
	out, err := optimize(ctx, pdf)
	if err != nil {
		slog.Info("PDF kept as uploaded: optimizing failed", "bytes", len(pdf), "error", err)
		return pdf
	}
	if len(out) >= len(pdf) {
		return pdf
	}
	return out
}

func optimize(ctx context.Context, pdf []byte) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, errPanic{r}
		}
	}()
	// The stateless configuration: the default one reads and writes a config.yml in the user's config dir,
	// which a Lambda can't write.
	conf := model.NewStatelessConfiguration()
	conf.OptimizeDuplicateContentStreams = true // pages drawn from the same content (templates, repeated backgrounds)
	var buf bytes.Buffer
	if err := api.Optimize(ctx, bytes.NewReader(pdf), &buf, conf, nil); err != nil {
		return nil, err
	}
	// Read the result back: what visitors download must still be a PDF a reader opens.
	if _, err := api.ReadContext(ctx, bytes.NewReader(buf.Bytes()), model.NewStatelessConfiguration()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type errPanic struct{ v any }

func (e errPanic) Error() string { return "panic while optimizing" }
