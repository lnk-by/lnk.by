// Package botua decides, from a User-Agent alone, whether a request comes from a bot. It is the single
// source of truth for "is this a bot" (click statistics, click limits, notifications, routing's
// device == "bot", page-exit beacons) and a leaf package, so both stats and preview can use it without
// an import cycle.
//
// A request is a bot when any of these says so (docs/CLICK_EVENTS.md, "How bots are detected"):
//  1. github.com/mileusna/useragent flags it: named crawlers (Googlebot, Bingbot, …), a browser name
//     containing "bot", or any User-Agent carrying a URL ("+https://…/bot.html").
//  2. It is a messenger/social link-preview fetcher (IsPreviewCrawler: WhatsApp, Telegram, Viber, …).
//  3. It is empty, a script / HTTP library (curl, python-requests, Go-http-client, okhttp, …), a
//     headless browser, or a product token named like a crawler ("XyzBot/1.0", "FooSpider/2").
//
// Bots that pose as an ordinary browser (e.g. email link scanners) can't be told apart by the
// User-Agent and are still counted as people.
package botua

import (
	"strings"

	"github.com/mileusna/useragent"
)

// IsBot reports whether the User-Agent belongs to a bot, crawler, link-preview fetcher or script.
func IsBot(ua string) bool {
	if strings.TrimSpace(ua) == "" {
		return true
	}
	return useragent.Parse(ua).Bot || IsPreviewCrawler(ua) || isScriptClient(ua)
}

// previewCrawlerUAs are case-insensitive substrings of the User-Agents messenger/social link-preview
// bots send. Generic search crawlers (Googlebot/Bingbot) are deliberately excluded so they still follow
// the redirect and index the real destination (they are bots for IsBot all the same).
var previewCrawlerUAs = []string{
	"facebookexternalhit", "facebookcatalog", "whatsapp", "telegrambot", "telegram", "slackbot",
	"slack-imgproxy", "twitterbot", "discordbot", "linkedinbot", "pinterest", "redditbot",
	"skypeuripreview", "vkshare", "viber", "line-podcast", "embedly", "iframely", "nuzzel",
	"flipboard", "tumblr", "mastodon", "snapchat", "bitlybot", "whatsapp/2",
}

// IsPreviewCrawler reports whether a User-Agent belongs to a link-preview bot (served OG tags, not a
// redirect, when a preview is cached). Client-side fetchers that pose as a normal browser (iMessage,
// Signal) fall through.
func IsPreviewCrawler(ua string) bool {
	ua = strings.ToLower(ua)
	for _, c := range previewCrawlerUAs {
		if strings.Contains(ua, c) {
			return true
		}
	}
	return false
}

// scriptPrefixes are lower-cased User-Agent prefixes of command-line tools and HTTP libraries whose
// names are too short or common to look for anywhere in the string ("java/" must open the UA: a browser
// never starts with it).
var scriptPrefixes = []string{"curl/", "wget/", "java/", "python/", "ruby", "node", "dart:io", "deno/", "bun/"}

// scriptTokens are lower-cased substrings distinctive enough to match anywhere: HTTP libraries,
// API tools, headless browsers and scraping frameworks.
var scriptTokens = []string{
	"python-requests", "python-urllib", "python-httpx", "aiohttp", "httpx/", "go-http-client",
	"okhttp", "apache-httpclient", "java-http-client", "libwww-perl", "node-fetch", "axios/", "undici",
	"postmanruntime", "insomnia/", "httpie/", "guzzlehttp", "restsharp", "headlesschrome", "phantomjs",
	"scrapy", "lighthouse", "pagespeed",
}

// crawlerSuffixes mark a crawler when they end a product token's name ("AhrefsBot/7.0",
// "Baiduspider/2.0", "SemrushBot", "ia_archiver-crawler"). A plain case-insensitive substring "bot"
// is NOT used: it would match phone models such as "CUBOT X30" or a hypothetical "Robotics" app. The
// rule therefore needs the word to end a token immediately followed by "/" (a product/version token),
// or the token to be exactly "bot", "crawler" or "spider" — a phone model is never written "CUBOT/1.0".
var crawlerSuffixes = []string{"bot", "crawler", "spider", "scraper"}

func isScriptClient(ua string) bool {
	l := strings.ToLower(strings.TrimSpace(ua))
	for _, p := range scriptPrefixes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	for _, t := range scriptTokens {
		if strings.Contains(l, t) {
			return true
		}
	}
	return hasCrawlerToken(l)
}

// hasCrawlerToken scans the lower-cased UA for a product token "name/…" whose name ends with a
// crawler suffix, or a whole word equal to one.
func hasCrawlerToken(l string) bool {
	isWord := func(r byte) bool {
		return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.'
	}
	for i := 0; i < len(l); {
		if !isWord(l[i]) {
			i++
			continue
		}
		j := i
		for j < len(l) && isWord(l[j]) {
			j++
		}
		word := l[i:j]
		product := j < len(l) && l[j] == '/'
		for _, s := range crawlerSuffixes {
			if word == s || (product && strings.HasSuffix(word, s)) {
				return true
			}
		}
		i = j
	}
	return false
}
