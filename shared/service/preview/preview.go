// Package preview gives short links a rich messenger/social preview (the thumbnail card apps like
// WhatsApp show). On create we fetch the target's Open Graph tags and cache them; on redirect, when
// the request is a known link-preview crawler, we serve a tiny HTML page carrying those tags instead
// of a 302 — so the card shows even for targets the crawler can't scrape through a redirect.
package preview

import (
	"html"
	"strings"
)

// Meta is the cached preview of a short link's target. The json tags are the API contract the web
// app and openapi.yaml expect (lowercase); without them the batch endpoint would emit Title/Image/…
// and the UI would never find the thumbnail.
type Meta struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Image       string `json:"image"` // absolute URL of the thumbnail (og:image / twitter:image), or our re-hosted copy
	// Favicon is the target's resolved icon URL. Transient — set by parse, used only during capture to
	// render a fallback card when the target ships no og:image; it is never persisted or served.
	Favicon string `json:"-"`
	// Generated marks a captured image that is our own rendered card (the target had no og:image, or a
	// landing page), not a re-hosted og:image — such a card is redrawn with the owner's custom text.
	// Persisted in link_preview.generated; never served.
	Generated bool `json:"-"`
	// CardIcon is the PNG (≤128px) of the favicon drawn on a generated card, kept in
	// link_preview.card_icon so the card can be redrawn later (custom text, reset) without fetching the
	// site again. Nil = a monogram card. Never served.
	CardIcon []byte `json:"-"`
	// SourceImage is the target's own og:image URL behind a re-hosted Image ("" for a generated card),
	// kept in link_preview.source_image so an automatic refresh sees a change without re-downloading.
	SourceImage string `json:"-"`
}

func (m Meta) Empty() bool { return m.Title == "" && m.Description == "" && m.Image == "" }

// crawlerUAs are case-insensitive substrings of the User-Agents messenger/social link-preview bots
// send. Generic search crawlers (Googlebot/Bingbot) are deliberately excluded so they still follow
// the redirect and index the real destination.
var crawlerUAs = []string{
	"facebookexternalhit", "facebookcatalog", "whatsapp", "telegrambot", "telegram", "slackbot",
	"slack-imgproxy", "twitterbot", "discordbot", "linkedinbot", "pinterest", "redditbot",
	"skypeuripreview", "vkshare", "viber", "line-podcast", "embedly", "iframely", "nuzzel",
	"flipboard", "tumblr", "mastodon", "snapchat", "bitlybot", "whatsapp/2",
}

// IsCrawler reports whether a User-Agent belongs to a link-preview bot (so we serve OG tags, not a
// redirect). Client-side fetchers that pose as a normal browser (iMessage, Signal) fall through.
func IsCrawler(ua string) bool {
	ua = strings.ToLower(ua)
	for _, c := range crawlerUAs {
		if strings.Contains(ua, c) {
			return true
		}
	}
	return false
}

// AbsoluteImage makes a re-hosted (root-relative) preview image absolute using the request base
// (scheme://host), as crawlers require; an external image URL passes through unchanged.
func AbsoluteImage(img, base string) string {
	if strings.HasPrefix(img, "/") {
		return base + img
	}
	return img
}

// HTML renders the minimal OG/Twitter-card page for a crawler. og:url is the short link so the card
// still clicks back through the shortener (keeping tracking); the image/title/description come from
// the target. A meta-refresh to the target is a safety net for a mis-detected human.
func HTML(m Meta, shortURL, target string) string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8">`)
	prop := func(p, c string) {
		if c != "" {
			b.WriteString(`<meta property="` + p + `" content="` + e(c) + `">`)
		}
	}
	name := func(p, c string) {
		if c != "" {
			b.WriteString(`<meta name="` + p + `" content="` + e(c) + `">`)
		}
	}
	prop("og:title", m.Title)
	prop("og:description", m.Description)
	prop("og:image", m.Image)
	prop("og:url", shortURL)
	if m.Image != "" {
		name("twitter:card", "summary_large_image")
		name("twitter:image", m.Image)
	} else {
		name("twitter:card", "summary")
	}
	name("twitter:title", m.Title)
	name("twitter:description", m.Description)
	if m.Title != "" {
		b.WriteString(`<title>` + e(m.Title) + `</title>`)
	}
	if target != "" {
		b.WriteString(`<meta http-equiv="refresh" content="0;url=` + e(target) + `">`)
	}
	b.WriteString(`</head><body><a href="` + e(target) + `">Continue</a></body></html>`)
	return b.String()
}
