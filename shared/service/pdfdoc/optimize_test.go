package pdfdoc

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bloatedPDF builds a valid PDF of n pages, each with its own copy of the same long content stream — the
// duplication a lossless clean-up removes.
func bloatedPDF(n int) []byte {
	stream := strings.Repeat("BT /F1 12 Tf 40 700 Td (The same line of brochure text, again and again.) Tj ET\n", 200)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"", // pages, filled below
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var kids []string
	for range n {
		page, content := len(objs)+1, len(objs)+2
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", content),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
		kids = append(kids, fmt.Sprintf("%d 0 R", page))
	}
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n)

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func TestOptimizeShrinksAndKeepsAReadablePDF(t *testing.T) {
	in := bloatedPDF(3)
	out := Optimize(t.Context(), in)
	assert.Less(t, len(out), len(in)/2, "the duplicate page contents are stored once")
	pages, err := api.PageCount(t.Context(), bytes.NewReader(out), model.NewStatelessConfiguration())
	require.NoError(t, err)
	assert.Equal(t, 3, pages)
}

func TestOptimizeKeepsWhatItCantImprove(t *testing.T) {
	junk := []byte("%PDF-1.4\nthis is not really a PDF")
	assert.Equal(t, junk, Optimize(t.Context(), junk), "an unreadable PDF is kept as uploaded")
	assert.Equal(t, []byte(nil), Optimize(t.Context(), nil))
}
