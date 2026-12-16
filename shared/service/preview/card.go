package preview

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	xdraw "golang.org/x/image/draw"
)

// The card renderer composes our own preview thumbnail for targets that ship no og:image (and, later,
// for our own landing pages). It's the deterministic, cheap alternative to a headless screenshot: a
// dark card with a per-domain accent, the page title + description, a favicon-or-monogram icon, and
// lnk.by branding — so even a bare link previews richly in a messenger. Standard 1.91:1 OG ratio.
const (
	cardW   = 1200
	cardH   = 630
	cardPad = 72
)

var (
	cardBg      = color.RGBA{0x0b, 0x12, 0x20, 0xff} // dark navy ground — always high-contrast with text
	cardTitle   = color.RGBA{0xf8, 0xfa, 0xfc, 0xff} // near-white
	cardSubtle  = color.RGBA{0x94, 0xa3, 0xb8, 0xff} // slate — description + brand
	cardDivider = color.RGBA{0x1e, 0x29, 0x3b, 0xff}
	cardWhite   = color.RGBA{0xff, 0xff, 0xff, 0xff}
	// Accents are picked deterministically per domain, so one site always renders the same colour.
	cardAccents = []color.RGBA{
		{0x63, 0x66, 0xf1, 0xff}, // indigo
		{0x10, 0xb9, 0x81, 0xff}, // emerald
		{0xf4, 0x3f, 0x5e, 0xff}, // rose
		{0xf5, 0x9e, 0x0b, 0xff}, // amber
		{0x0e, 0xa5, 0xe9, 0xff}, // sky
		{0x8b, 0x5c, 0xf6, 0xff}, // violet
	}
)

// Fonts are embedded (the Go typeface, via x/image) so there's no file to ship or font to miss.
var (
	regularFont *opentype.Font
	boldFont    *opentype.Font
)

func init() {
	regularFont, _ = opentype.Parse(goregular.TTF)
	boldFont, _ = opentype.Parse(gobold.TTF)
}

func newFace(f *opentype.Font, size float64) font.Face {
	face, _ := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	return face
}

// cardData is the content a rendered card draws. icon is optional — a monogram is drawn when it's nil.
// bgHex/textHex/accentHex are optional "#rrggbb" theme colours (e.g. a landing page's own palette); an
// empty or unparseable value falls back to the default dark card.
type cardData struct {
	title       string
	description string
	domain      string
	icon        image.Image
	bgHex       string
	textHex     string
	accentHex   string
}

// renderCard draws the card and returns it as a JPEG. The output is a flat design, so it encodes to a
// few tens of KB — well under every messenger's size limit.
func renderCard(d cardData) ([]byte, error) {
	if regularFont == nil || boldFont == nil {
		return nil, fmt.Errorf("card fonts unavailable")
	}
	// Palette: the page's own theme colours when given (so a landing-page card looks like the page),
	// else the default dark card. Text/subtle/divider derive from (text, bg) so contrast always holds.
	bg, titleCol, subtleCol, dividerCol := cardBg, cardTitle, cardSubtle, cardDivider
	accent := accentFor(d.domain)
	if bgC, ok := parseHex(d.bgHex); ok {
		bg = bgC
		if txC, ok2 := parseHex(d.textHex); ok2 {
			titleCol = txC
		} else {
			titleCol = contrastText(bg)
		}
		subtleCol = blend(titleCol, bg, 0.42)
		dividerCol = blend(bg, titleCol, 0.16)
	}
	if acC, ok := parseHex(d.accentHex); ok {
		accent = acC
	}

	img := image.NewRGBA(image.Rect(0, 0, cardW, cardH))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)

	maxTextW := cardW - 2*cardPad

	// Icon / monogram, top-left.
	iconBox := image.Rect(cardPad, cardPad, cardPad+128, cardPad+128)
	drawIcon(img, iconBox, accent, d)

	// Title — bold, up to two lines.
	titleText := firstNonEmpty(d.title, d.domain)
	titleFace := newFace(boldFont, 58)
	defer func() { _ = titleFace.Close() }()
	y := iconBox.Max.Y + 64
	titleLineH := titleFace.Metrics().Height.Ceil() + 6
	for _, ln := range wrapText(titleFace, titleText, maxTextW, 2) {
		drawText(img, titleFace, titleCol, cardPad, y, ln)
		y += titleLineH
	}

	// Description — regular, up to two lines, muted.
	if strings.TrimSpace(d.description) != "" {
		descFace := newFace(regularFont, 30)
		defer func() { _ = descFace.Close() }()
		y += 14
		descLineH := descFace.Metrics().Height.Ceil() + 4
		for _, ln := range wrapText(descFace, d.description, maxTextW, 2) {
			drawText(img, descFace, subtleCol, cardPad, y, ln)
			y += descLineH
		}
	}

	// Footer — divider, lnk.by on the right so it reads as our preview, and the domain (accent) on the
	// left UNLESS it just repeats the title (a domain-only fallback card), to avoid showing it twice.
	footFace := newFace(regularFont, 28)
	defer func() { _ = footFace.Close() }()
	footY := cardH - cardPad
	drawRect(img, image.Rect(cardPad, footY-44, cardW-cardPad, footY-43), dividerCol)
	brand := "lnk.by"
	brandW := font.MeasureString(footFace, brand).Ceil()
	drawText(img, footFace, subtleCol, cardW-cardPad-brandW, footY, brand)
	if domain := strings.TrimSpace(d.domain); domain != "" && domain != strings.TrimSpace(titleText) {
		drawText(img, footFace, accent, cardPad, footY, truncateToWidth(footFace, domain, maxTextW-brandW-32))
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// drawIcon draws the favicon on a white tile, or — when there's no usable icon — a domain monogram on
// an accent tile.
func drawIcon(dst *image.RGBA, box image.Rectangle, accent color.RGBA, d cardData) {
	if d.icon != nil {
		drawRect(dst, box, cardWhite)
		fitImage(dst, box.Inset(14), d.icon)
		return
	}
	drawRect(dst, box, accent)
	letter := monogram(firstNonEmpty(d.domain, d.title))
	mf := newFace(boldFont, 68)
	defer func() { _ = mf.Close() }()
	w := font.MeasureString(mf, letter).Ceil()
	met := mf.Metrics()
	tx := box.Min.X + (box.Dx()-w)/2
	ty := box.Min.Y + (box.Dy()+met.Ascent.Ceil()-met.Descent.Ceil())/2
	drawText(dst, mf, contrastText(accent), tx, ty, letter) // legible on any accent (light or dark)
}

// parseHex parses "#rgb" / "#rrggbb" (with or without the #) into an opaque colour.
func parseHex(s string) (color.RGBA, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return color.RGBA{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.RGBA{}, false
	}
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}, true
}

// blend mixes a toward b by t∈[0,1].
func blend(a, b color.RGBA, t float64) color.RGBA {
	mix := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t) }
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 0xff}
}

// contrastText returns a light or dark text colour that reads on c.
func contrastText(c color.RGBA) color.RGBA {
	if 0.299*float64(c.R)+0.587*float64(c.G)+0.114*float64(c.B) < 140 {
		return color.RGBA{0xf8, 0xfa, 0xfc, 0xff} // light text on a dark colour
	}
	return color.RGBA{0x14, 0x16, 0x1b, 0xff} // dark text on a light colour
}

// fitImage scales src to fit inside box (preserving aspect, never upscaling past the box) and centres it.
func fitImage(dst *image.RGBA, box image.Rectangle, src image.Image) {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return
	}
	scale := math.Min(float64(box.Dx())/float64(sw), float64(box.Dy())/float64(sh))
	nw, nh := int(float64(sw)*scale), int(float64(sh)*scale)
	if nw < 1 || nh < 1 {
		return
	}
	ox := box.Min.X + (box.Dx()-nw)/2
	oy := box.Min.Y + (box.Dy()-nh)/2
	xdraw.CatmullRom.Scale(dst, image.Rect(ox, oy, ox+nw, oy+nh), src, sb, xdraw.Over, nil)
}

func drawText(dst *image.RGBA, f font.Face, c color.Color, x, baseline int, s string) {
	(&font.Drawer{Dst: dst, Src: image.NewUniform(c), Face: f, Dot: fixed.P(x, baseline)}).DrawString(s)
}

func drawRect(dst *image.RGBA, r image.Rectangle, c color.Color) {
	draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
}

func accentFor(domain string) color.RGBA {
	h := fnv.New32a()
	_, _ = h.Write([]byte(domain))
	return cardAccents[int(h.Sum32())%len(cardAccents)]
}

// monogram returns the first letter/digit of s, upper-cased; "?" when there's none.
func monogram(s string) string {
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "?"
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// wrapText greedily packs s into at most maxLines lines no wider than maxW; the last line is ellipsised
// when the text overflows. A single word wider than the line is hard-truncated.
func wrapText(f font.Face, s string, maxW, maxLines int) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Fields(s) {
		cand := w
		if cur != "" {
			cand = cur + " " + w
		}
		if fits(f, cand, maxW) {
			cur = cand
			continue
		}
		if cur != "" {
			lines = append(lines, cur)
			if len(lines) == maxLines {
				lines[maxLines-1] = ellipsize(f, lines[maxLines-1], maxW)
				return lines
			}
		}
		cur = w
		if !fits(f, cur, maxW) {
			cur = truncateToWidth(f, cur, maxW)
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		lines[maxLines-1] = ellipsize(f, lines[maxLines-1], maxW)
	}
	return lines
}

func fits(f font.Face, s string, maxW int) bool {
	return font.MeasureString(f, s).Ceil() <= maxW
}

// truncateToWidth drops trailing runes until s fits maxW.
func truncateToWidth(f font.Face, s string, maxW int) string {
	r := []rune(s)
	for len(r) > 0 && !fits(f, string(r), maxW) {
		r = r[:len(r)-1]
	}
	return string(r)
}

// ellipsize appends "…" to line, trimming trailing runes until line+"…" fits maxW.
func ellipsize(f font.Face, line string, maxW int) string {
	if fits(f, line+"…", maxW) {
		return line + "…"
	}
	r := []rune(line)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if cand := strings.TrimSpace(string(r)) + "…"; fits(f, cand, maxW) {
			return cand
		}
	}
	return "…"
}
