package preview

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"strings"
	"testing"
)

// resizeToJPEG downscales an oversized image so its longest side is ≤1200 and re-encodes as JPEG —
// the messenger-safe form. A smaller image keeps its dimensions.
func TestResizeToJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2000, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 2000; x++ {
			src.Set(x, y, color.RGBA{uint8(x), uint8(y), 120, 255})
		}
	}
	var in bytes.Buffer
	if err := png.Encode(&in, src); err != nil {
		t.Fatal(err)
	}
	out, err := resizeToJPEG(in.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	img, format, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Errorf("format = %q, want jpeg", format)
	}
	if img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 600 {
		t.Errorf("dims = %v, want 1200x600", img.Bounds().Size())
	}
	if len(out) > 300_000 {
		t.Errorf("output %d bytes exceeds target", len(out))
	}
}

// The SSRF guard must refuse to fetch private/loopback/link-local addresses (incl. the cloud
// metadata endpoint), even though the URLs are syntactically valid.
func TestFetchBlocksPrivate(t *testing.T) {
	for _, u := range []string{
		"http://127.0.0.1:1/",                      // loopback
		"http://10.0.0.1/",                         // RFC1918
		"http://192.168.1.1/",                      // RFC1918
		"http://169.254.169.254/latest/meta-data/", // cloud metadata (link-local)
	} {
		if _, err := Fetch(context.Background(), u); err == nil {
			t.Errorf("expected %s to be blocked by the SSRF guard", u)
		}
	}
}

func TestIsCrawler(t *testing.T) {
	yes := []string{
		"WhatsApp/2.23.20.0 A",
		"facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)",
		"TelegramBot (like TwitterBot)",
		"Mozilla/5.0 (compatible; Discordbot/2.0)",
		"Slackbot-LinkExpanding 1.0",
		"LinkedInBot/1.0",
	}
	for _, ua := range yes {
		if !IsCrawler(ua) {
			t.Errorf("expected crawler: %q", ua)
		}
	}
	no := []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15) Safari/605.1.15",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0) AppleWebKit/605.1.15",
		"", "curl/8.0",
	}
	for _, ua := range no {
		if IsCrawler(ua) {
			t.Errorf("did not expect crawler: %q", ua)
		}
	}
}

func TestParseOG(t *testing.T) {
	base, _ := url.Parse("https://example.com/a/b")
	html := `<html><head>
		<title>Fallback Title</title>
		<meta property="og:title" content="Real Title">
		<meta property="og:description" content="A nice description.">
		<meta property="og:image" content="/img/thumb.png">
		<meta name="description" content="meta desc">
	</head><body>…</body></html>`
	m := parse(strings.NewReader(html), base)
	if m.Title != "Real Title" {
		t.Errorf("title = %q", m.Title)
	}
	if m.Description != "A nice description." {
		t.Errorf("description = %q", m.Description)
	}
	if m.Image != "https://example.com/img/thumb.png" { // relative resolved against base
		t.Errorf("image = %q", m.Image)
	}
}

func TestParseFallbacks(t *testing.T) {
	base, _ := url.Parse("https://site.test/page")
	// no og: tags → fall back to <title>, meta description, and favicon
	html := `<html><head><title>Page Title</title>
		<meta name="description" content="Desc here">
		<link rel="shortcut icon" href="https://cdn.test/fav.ico"></head></html>`
	m := parse(strings.NewReader(html), base)
	if m.Title != "Page Title" || m.Description != "Desc here" || m.Image != "https://cdn.test/fav.ico" {
		t.Errorf("fallbacks: %+v", m)
	}

	// no favicon at all → default to /favicon.ico on the host
	m2 := parse(strings.NewReader(`<html><head><title>X</title></head></html>`), base)
	if m2.Image != "https://site.test/favicon.ico" {
		t.Errorf("default favicon = %q", m2.Image)
	}
}

func TestNormalizeImage(t *testing.T) {
	cases := map[string]string{
		"https://i.ytimg.com/vi/BqrWdMQnqPE/maxresdefault.jpg?v=6b2":        "https://i.ytimg.com/vi/BqrWdMQnqPE/hqdefault.jpg",
		"https://i.ytimg.com/vi/nAgHlZ2XXVk/hqdefault.jpg?sqp=-oay&rs=AOn": "https://i.ytimg.com/vi/nAgHlZ2XXVk/hqdefault.jpg",
		"https://i.ytimg.com/vi/abc/sddefault.jpg":                        "https://i.ytimg.com/vi/abc/hqdefault.jpg",
		"https://example.com/thumb.png":                                   "https://example.com/thumb.png", // untouched
	}
	for in, want := range cases {
		if got := normalizeImage(in); got != want {
			t.Errorf("normalizeImage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTML(t *testing.T) {
	out := HTML(Meta{Title: "T", Description: "D", Image: "https://i/x.png"}, "https://lnk.by/abc", "https://target.com")
	for _, want := range []string{
		`property="og:title" content="T"`,
		`property="og:description" content="D"`,
		`property="og:image" content="https://i/x.png"`,
		`property="og:url" content="https://lnk.by/abc"`,
		`name="twitter:card" content="summary_large_image"`,
		`url=https://target.com`, // meta-refresh fallback
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML missing %q", want)
		}
	}
	// no image → summary card, no og:image
	plain := HTML(Meta{Title: "T"}, "https://lnk.by/abc", "https://t.com")
	if strings.Contains(plain, "og:image") || !strings.Contains(plain, `content="summary"`) {
		t.Errorf("plain card wrong: %s", plain)
	}
}
