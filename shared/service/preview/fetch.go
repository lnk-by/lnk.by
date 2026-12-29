package preview

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const maxBody = 1 << 20 // 1 MB — preview tags live in the <head>; no need to read whole pages.

// crawlerFetchUA presents us as a social link-preview crawler so UA-gating sites (e.g. share.google)
// serve their rich Open Graph page; our identifier is appended so the request stays honest.
const crawlerFetchUA = "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php) lnkby-preview/1.0 (+https://lnk.by)"

// isPublic rejects loopback, private (RFC1918/ULA), link-local (incl. cloud metadata 169.254.169.254),
// unspecified and multicast addresses — the SSRF guard for fetching user-submitted URLs.
func isPublic(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast())
}

// httpClient builds the client for every outbound preview request (page, og:image, favicon). It is
// safeClient; tests swap it to reach their loopback httptest servers.
var httpClient = safeClient

// safeClient dials only public IPs. It resolves the host itself and dials the resolved IP, so a DNS
// name can't point at a private address (and redirect hops are re-checked, since every dial passes
// through here).
func safeClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
			}
			return nil
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				for _, ip := range ips {
					if !isPublic(ip) {
						return nil, fmt.Errorf("blocked non-public address %s", ip)
					}
				}
				return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
		},
	}
}

// Fetch retrieves the target's preview metadata (SSRF-safe, size-limited, HTML only).
func Fetch(ctx context.Context, target string) (Meta, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Meta{}, fmt.Errorf("unsupported target URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Meta{}, err
	}
	req.Header.Set("User-Agent", crawlerFetchUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	resp, err := httpClient().Do(req)
	if err != nil {
		return Meta{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return Meta{}, fmt.Errorf("target returned status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "html") {
		return Meta{}, fmt.Errorf("target is not HTML (%s)", ct)
	}
	return parse(io.LimitReader(resp.Body, maxBody), resp.Request.URL), nil
}

// parse pulls og:/twitter:/standard tags from a page's <head>, resolving relative image/favicon URLs
// against the final URL. Precedence: og:image > twitter:image. The card icon is the largest declared
// <link rel=…icon> (apple-touch-icon counts as 180px when it gives no size; SVG is skipped, the card can't
// draw it), else /favicon.ico.
// iconRank scores a <link> as the card icon: its declared size (the largest of "sizes"), 180 for an
// apple-touch-icon without one, 16 for a plain icon without one; 0 = not a usable icon (not an icon link,
// no href, a mask-icon, SVG).
func iconRank(rel, href, sizes, typ string) int {
	if href == "" || !strings.Contains(rel, "icon") || strings.Contains(rel, "mask-icon") {
		return 0
	}
	if strings.Contains(strings.ToLower(typ), "svg") || strings.HasSuffix(strings.ToLower(strings.SplitN(href, "?", 2)[0]), ".svg") {
		return 0
	}
	best := 0
	for _, sz := range strings.Fields(strings.ToLower(sizes)) {
		if w, _, ok := strings.Cut(sz, "x"); ok {
			if n, err := strconv.Atoi(w); err == nil && n > best {
				best = n
			}
		}
	}
	switch {
	case best > 0:
		return best
	case strings.Contains(rel, "apple-touch-icon"):
		return 180
	default:
		return 16
	}
}

func parse(r io.Reader, base *url.URL) Meta {
	var m Meta
	var title, metaDesc, favicon string
	iconSize := 0
	z := html.NewTokenizer(r)
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.EndTagToken {
			if name, _ := z.TagName(); string(name) == "head" {
				break // everything we want is in <head>
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		t := z.Token()
		switch t.Data {
		case "meta":
			var property, nm, content string
			for _, a := range t.Attr {
				switch a.Key {
				case "property":
					property = strings.ToLower(a.Val)
				case "name":
					nm = strings.ToLower(a.Val)
				case "content":
					content = a.Val
				}
			}
			switch property {
			case "og:title":
				setIfEmpty(&m.Title, content)
			case "og:description":
				setIfEmpty(&m.Description, content)
			case "og:image", "og:image:url", "og:image:secure_url":
				setIfEmpty(&m.Image, content)
			}
			switch nm {
			case "description":
				setIfEmpty(&metaDesc, content)
			case "twitter:image", "twitter:image:src":
				setIfEmpty(&m.Image, content)
			case "twitter:title":
				setIfEmpty(&title, content)
			}
		case "title":
			if title == "" && z.Next() == html.TextToken {
				title = strings.TrimSpace(z.Token().Data)
			}
		case "link":
			var rel, href, sizes, typ string
			for _, a := range t.Attr {
				switch a.Key {
				case "rel":
					rel = strings.ToLower(a.Val)
				case "href":
					href = a.Val
				case "sizes":
					sizes = a.Val
				case "type":
					typ = a.Val
				}
			}
			if n := iconRank(rel, href, sizes, typ); n > iconSize {
				favicon, iconSize = href, n
			}
		}
	}
	setIfEmpty(&m.Title, title)
	setIfEmpty(&m.Description, metaDesc)
	// Favicon is kept separate from Image: Image holds only a real preview image (og:/twitter:). When a
	// page ships none, Image stays empty and the capture step renders our own card — optionally using
	// this favicon as the card's icon. Default to /favicon.ico when the page declares no icon link.
	if favicon == "" && base != nil {
		favicon = base.Scheme + "://" + base.Host + "/favicon.ico"
	}
	m.Favicon = absolute(base, favicon)
	m.Image = normalizeImage(absolute(base, m.Image))
	m.Title = clip(m.Title, 200)       // messengers show one line; keep the store tidy
	m.Description = clip(m.Description, 300) // ~two lines in a card
	return m
}

// ytThumb matches a YouTube thumbnail URL of any resolution variant (with any query string).
var ytThumb = regexp.MustCompile(`^(https?://i\.ytimg\.com/vi/[^/?#]+)/(?:maxres|sd|hq|mq)?default\.jpg`)

// normalizeImage swaps YouTube's maxresdefault thumbnail (often >300 KB, past messenger preview size
// limits, so the card shows no image) for hqdefault — small, always present — and drops the heavy
// signed query params. Non-YouTube images pass through unchanged. A general fix (re-host + resize any
// og:image) is a larger follow-up.
func normalizeImage(img string) string {
	if m := ytThumb.FindStringSubmatch(img); m != nil {
		return m[1] + "/hqdefault.jpg"
	}
	return img
}

// clip trims to at most max runes, breaking at the last space near the limit and adding an ellipsis.
func clip(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	cut := max
	for i := max; i > max-24 && i > 0; i-- {
		if r[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimSpace(string(r[:cut])) + "…"
}

func setIfEmpty(dst *string, v string) {
	if *dst == "" && strings.TrimSpace(v) != "" {
		*dst = v
	}
}

// absolute resolves a possibly-relative URL against the page's final URL.
func absolute(base *url.URL, ref string) string {
	if ref == "" || base == nil {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return base.ResolveReference(u).String()
}
