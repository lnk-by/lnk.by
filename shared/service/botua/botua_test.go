package botua

import "testing"

func TestIsBot(t *testing.T) {
	cases := []struct {
		name string
		ua   string
		bot  bool
	}{
		// bots
		{"empty", "", true},
		{"blank", "   ", true},
		{"curl", "curl/8.4.0", true},
		{"wget", "Wget/1.21.4", true},
		{"python-requests", "python-requests/2.31.0", true},
		{"python-urllib", "Python-urllib/3.11", true},
		{"httpx", "python-httpx/0.27.0", true},
		{"aiohttp", "Python/3.12 aiohttp/3.9.1", true},
		{"go", "Go-http-client/1.1", true},
		{"go2", "Go-http-client/2.0", true},
		{"okhttp", "okhttp/4.12.0", true},
		{"java", "Java/17.0.2", true},
		{"java http client", "Java-http-client/21.0.1", true},
		{"apache", "Apache-HttpClient/4.5.14 (Java/17.0.8)", true},
		{"perl", "libwww-perl/6.72", true},
		{"node-fetch", "node-fetch/1.0 (+https://github.com/bitinn/node-fetch)", true},
		{"node", "node", true},
		{"axios", "axios/1.6.2", true},
		{"undici", "undici", true},
		{"postman", "PostmanRuntime/7.36.0", true},
		{"scrapy", "Scrapy/2.11.0 (+https://scrapy.org)", true},
		{"whatsapp", "WhatsApp/2.23.20.0", true},
		{"whatsapp android", "WhatsApp/2.23.20.0 A", true},
		{"telegram", "TelegramBot (like TwitterBot)", true},
		{"viber", "Viber/20.6.0", true},
		{"discord", "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)", true},
		{"slack", "Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)", true},
		{"googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", true},
		{"gptbot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; GPTBot/1.1; +https://openai.com/gptbot", true},
		{"ahrefs no url", "Mozilla/5.0 (compatible; AhrefsBot/7.0)", true},
		{"baiduspider no url", "Mozilla/5.0 (compatible; Baiduspider/2.0)", true},
		{"headless", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/120.0.0.0 Safari/537.36", true},

		// people
		{"chrome desktop", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", false},
		{"mac chrome", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36", false},
		{"iphone safari", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.1 Mobile/15E148 Safari/604.1", false},
		{"android chrome", "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.6099.144 Mobile Safari/537.36", false},
		{"samsung browser", "Mozilla/5.0 (Linux; Android 13; SAMSUNG SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/23.0 Chrome/115.0.0.0 Mobile Safari/537.36", false},
		{"firefox", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:121.0) Gecko/20100101 Firefox/121.0", false},
		{"edge", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.2210.91", false},
		{"cubot phone", "Mozilla/5.0 (Linux; Android 10; CUBOT X30) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.6099.144 Mobile Safari/537.36", false},
		{"cubot phone build", "Mozilla/5.0 (Linux; Android 11; KINGKONG 5 Pro Build/RP1A.200720.011; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/96.0.4664.104 Mobile Safari/537.36 CUBOT", false},
		{"instagram in-app", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Instagram 307.0.0.34.111", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsBot(c.ua); got != c.bot {
				t.Errorf("IsBot(%q) = %v, want %v", c.ua, got, c.bot)
			}
		})
	}
}

func TestIsPreviewCrawler(t *testing.T) {
	for _, ua := range []string{"WhatsApp/2.23.20.0", "facebookexternalhit/1.1", "TelegramBot (like TwitterBot)", "Viber/20.6.0"} {
		if !IsPreviewCrawler(ua) {
			t.Errorf("IsPreviewCrawler(%q) = false", ua)
		}
	}
	// search engines follow the redirect: bots, but not preview crawlers
	g := "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
	if IsPreviewCrawler(g) || !IsBot(g) {
		t.Errorf("Googlebot: IsPreviewCrawler should be false and IsBot true")
	}
}
