package landingpage

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
)

// A document (docs/BROCHURE.md) is an uploaded PDF shown on a page as images of its pages: package pdfdoc
// renders it, StoreDocument stores the files, and the page's config keeps the Document (as a JSON string,
// so a per-language "document@<lang>" works like any translated text).

// UploadDocument is the upload kind of a document: one row for all its files, keyed by their folder.
const UploadDocument = "document"

// DocumentKeepPDF is the ref of a document upload that keeps the PDF itself for visitors to download (the
// brochure's "pdfDownload" on); any other ref stores only the page images.
const DocumentKeepPDF = "download"

// docOriginal is the file name of the uploaded PDF inside a document's folder (the download).
const docOriginal = "document.pdf"

// DocLink is a link area of a page, in percent of the page (top-left origin).
type DocLink struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	Href string  `json:"href"`
}

// RenderedPage is one page of a rendered PDF: JPEG images by width, its text and links.
type RenderedPage struct {
	WidthPt, HeightPt float64
	Text              string
	Links             []DocLink
	Images            map[int][]byte // width (px) → JPEG
}

// DocPage is a page of a stored document.
type DocPage struct {
	W     float64   `json:"w"` // size in points: the image's aspect ratio
	H     float64   `json:"h"`
	Text  string    `json:"text,omitempty"`
	Links []DocLink `json:"links,omitempty"`
}

// Document is what a page's config keeps about an uploaded PDF.
type Document struct {
	Base  string `json:"base"` // the folder of its files, root-relative, ending in "/"
	Name  string `json:"name"` // the uploaded file's name
	Bytes int64  `json:"bytes"`
	// NoDownload: the PDF itself was not kept (the page's "pdfDownload" was off at upload), only its page
	// images, so there is nothing to download. Documents stored before this existed all kept the PDF.
	NoDownload bool      `json:"noDownload,omitempty"`
	Widths     []int     `json:"widths"`
	Pages      []DocPage `json:"pages"`
}

// pageImage is the file name of page i (from 0) at width w.
func pageImage(i, w int) string { return fmt.Sprintf("p%d-%d.jpg", i+1, w) }

// SafeDocHref keeps a link of a PDF that a visitor may follow: http(s), mailto and tel only.
func SafeDocHref(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return "", false
		}
	case "mailto", "tel":
	default:
		return "", false
	}
	return u.String(), true
}

// StoreDocument stores a rendered PDF for an organization: the page images and, when keepPDF, the PDF
// itself (for the download; pass it already optimized), counted as one upload against the organization's
// storage. Returns the Document as the JSON string a page's config keeps.
func StoreDocument(ctx context.Context, orgID uuid.UUID, filename string, pdf []byte, keepPDF bool, pages []RenderedPage, widths []int) (string, error) {
	total := int64(0)
	if keepPDF {
		total = int64(len(pdf))
	}
	for _, p := range pages {
		for _, img := range p.Images {
			total += int64(len(img))
		}
	}
	if err := CheckStorage(ctx, &orgID, total, ""); err != nil {
		return "", err
	}
	dir := fmt.Sprintf("landingpages/images/%s/doc-%s/", orgID, service.UUID())
	doc := Document{Base: "/" + dir, Name: cleanDocName(filename), Bytes: int64(len(pdf)), NoDownload: !keepPDF, Widths: slices.Clone(widths)}
	var stored []string
	fail := func(err error) (string, error) {
		DeleteStored(ctx, stored)
		return "", err
	}
	for i, p := range pages {
		for _, w := range widths {
			img, ok := p.Images[w]
			if !ok {
				return fail(fmt.Errorf("page %d has no %d px image", i+1, w))
			}
			key := dir + pageImage(i, w)
			if err := store.PutBytes(ctx, key, img, "image/jpeg"); err != nil {
				return fail(fmt.Errorf("failed to store a page image: %w", err))
			}
			stored = append(stored, key)
		}
		doc.Pages = append(doc.Pages, DocPage{W: p.WidthPt, H: p.HeightPt, Text: strings.TrimSpace(p.Text), Links: p.Links})
	}
	if keepPDF {
		if err := store.PutBytes(ctx, dir+docOriginal, pdf, "application/pdf"); err != nil {
			return fail(fmt.Errorf("failed to store the PDF: %w", err))
		}
		stored = append(stored, dir+docOriginal)
	}
	if err := RecordUpload(ctx, &orgID, dir, UploadDocument, total); err != nil {
		return fail(err)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return fail(err)
	}
	return string(b), nil
}

// cleanDocName keeps the base name of an uploaded file, with a .pdf extension, for the download.
func cleanDocName(name string) string {
	name = strings.TrimSpace(path.Base(strings.ReplaceAll(name, "\\", "/")))
	if name == "" || name == "." || name == "/" {
		name = "document"
	}
	if !strings.EqualFold(path.Ext(name), ".pdf") {
		name += ".pdf"
	}
	return name
}

// ParseDocument reads a document from a page's config value; nil for none or anything malformed.
func ParseDocument(v any) *Document {
	s, _ := v.(string)
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var d Document
	if json.Unmarshal([]byte(s), &d) != nil || !docBase.MatchString(d.Base) || len(d.Pages) == 0 || len(d.Widths) == 0 {
		return nil
	}
	return &d
}

// docBase is the only folder a document may point at: one of the platform's own document folders (a
// hand-edited config can't point a page's images elsewhere).
var docBase = regexp.MustCompile(`^/landingpages/images/[0-9a-f-]{36}/doc-[0-9a-f-]{36}/$`)

// FirstPageImage is the image of a document's first page at its widest width (a link's preview card).
func (d *Document) FirstPageImage() string {
	return d.Base + pageImage(0, d.Widths[len(d.Widths)-1])
}

// docView is what the brochure layout renders.
type docView struct {
	Name     string
	Download string
	Pages    []docPageView
}

type docPageView struct {
	N      int
	Src    string
	Srcset template.Srcset
	W, H   int // the image's aspect ratio (for width/height attributes: no layout shift)
	Text   string
	Links  []docLinkView
	Eager  bool
}

type docLinkView struct {
	Href  string
	Style template.CSS
}

// brochureView prepares a document for the brochure layout; nil when the value isn't a document.
func brochureView(v any) *docView {
	d := ParseDocument(v)
	if d == nil {
		return nil
	}
	out := &docView{Name: d.Name}
	if !d.NoDownload {
		out.Download = d.Base + docOriginal
	}
	for i, p := range d.Pages {
		var set []string
		for _, w := range d.Widths {
			set = append(set, d.Base+pageImage(i, w)+" "+strconv.Itoa(w)+"w")
		}
		pv := docPageView{
			N:      i + 1,
			Src:    d.Base + pageImage(i, d.Widths[0]),
			Srcset: template.Srcset(strings.Join(set, ", ")), // our own paths (docBase) and fixed file names
			W:      int(p.W*10 + 0.5),
			H:      int(p.H*10 + 0.5),
			Text:   p.Text,
			Eager:  i < 2,
		}
		for _, l := range p.Links {
			href, ok := SafeDocHref(l.Href)
			if !ok {
				continue
			}
			pv.Links = append(pv.Links, docLinkView{Href: href, Style: template.CSS(fmt.Sprintf(
				"left:%.3f%%;top:%.3f%%;width:%.3f%%;height:%.3f%%", clampPct(l.X), clampPct(l.Y), clampPct(l.W), clampPct(l.H)))})
		}
		out.Pages = append(out.Pages, pv)
	}
	return out
}

func clampPct(v float64) float64 { return min(max(v, 0), 100) }
