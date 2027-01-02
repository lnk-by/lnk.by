package unavailable

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service/shorturl"
)

var browser = Visitor{Accept: "text/html,application/xhtml+xml,*/*;q=0.8", AppBase: "https://app.test"}

func TestWantsHTML(t *testing.T) {
	assert.True(t, browser.WantsHTML())
	assert.True(t, Visitor{Accept: "TEXT/HTML"}.WantsHTML())
	assert.False(t, Visitor{}.WantsHTML(), "curl sends */* or nothing")
	assert.False(t, Visitor{Accept: "*/*"}.WantsHTML())
	assert.False(t, Visitor{Accept: "application/json"}.WantsHTML())
}

func TestServerError(t *testing.T) {
	err := errors.New("db down")
	r := ForError(err, browser)
	assert.Equal(t, http.StatusInternalServerError, r.Status)
	assert.Equal(t, "text/html; charset=utf-8", r.Headers["Content-Type"])
	assert.Contains(t, r.Body, "Something went wrong on our side. Please try again.")
	assert.NotContains(t, r.Body, "db down", "internals never show")

	r = ForLookupError(context.Background(), "k", err, browser) // not a not-found: no classifying lookup
	assert.Equal(t, http.StatusInternalServerError, r.Status)
	assert.Contains(t, r.Body, "<h1>Something went wrong</h1>")

	r = ForError(err, Visitor{})
	assert.Equal(t, http.StatusInternalServerError, r.Status)
	assert.Equal(t, "application/json", r.Headers["Content-Type"])
	assert.JSONEq(t, `{"error":"db down"}`, r.Body, "an API client keeps today's body")
}

func TestForLimit(t *testing.T) {
	now := time.Date(2026, 12, 29, 14, 20, 0, 0, time.UTC)
	_, refused := ForLimit(&shorturl.ShortURL{TotalLimit: 3, DailyLimit: 2, HourlyLimit: 1}, browser, now)
	assert.False(t, refused)

	r, refused := ForLimit(&shorturl.ShortURL{TotalLimit: 3, DailyLimit: 2, HourlyLimit: 0}, browser, now)
	assert.True(t, refused)
	assert.Equal(t, http.StatusTooManyRequests, r.Status)
	assert.Equal(t, "2400", r.Headers["Retry-After"])
	assert.Contains(t, r.Body, `<time datetime="2026-12-29T15:00:00Z">2026-12-29 15:00 UTC</time>`)
	assert.Contains(t, r.Body, "This link has reached its hourly click limit")

	r, _ = ForLimit(&shorturl.ShortURL{TotalLimit: 3, DailyLimit: 0, HourlyLimit: 0}, browser, now)
	assert.Contains(t, r.Body, "This link has reached its daily click limit", "the longest wait wins")
	assert.Contains(t, r.Body, `datetime="2026-12-30T00:00:00Z"`, "the daily limit resets at UTC midnight")

	r, _ = ForLimit(&shorturl.ShortURL{TotalLimit: 0, DailyLimit: 0, HourlyLimit: 0}, browser, now)
	assert.Contains(t, r.Body, "This link has reached its click limit")
	assert.NotContains(t, r.Headers, "Retry-After")

	r, _ = ForLimit(&shorturl.ShortURL{TotalLimit: 0}, Visitor{AcceptLanguage: "ru"}, now)
	assert.Equal(t, "application/json", r.Headers["Content-Type"])
	assert.JSONEq(t, `{"error":"Лимит переходов по этой ссылке исчерпан"}`, r.Body)
}

func TestRenderEscapes(t *testing.T) {
	page := Render(NotFound, time.Time{}, "en", `https://app.test/"><script>alert(1)</script>`)
	assert.NotContains(t, page, "<script>alert(1)")
	assert.Contains(t, page, `%22%3e%3cscript%3e`, "escaped inside the href")
	assert.NotContains(t, page, "<script>", "no script without a time to format")

	page = Render(NotFound, time.Time{}, "en", "javascript:alert(1)")
	assert.NotContains(t, page, "javascript:alert")
	assert.Contains(t, page, "#ZgotmplZ", "html/template refuses an unsafe URL")

	assert.NotContains(t, Render(NotFound, time.Time{}, "en", ""), "<footer>", "no app link, no footer")
	assert.Contains(t, Render("bogus", time.Time{}, "xx", ""), "<h1>Something went wrong</h1>", "unknown reason/lang fall back")
}

func TestRenderEveryReasonEveryLanguage(t *testing.T) {
	at := time.Date(2027, 1, 2, 3, 4, 0, 0, time.UTC)
	for lang, c := range catalog {
		for _, reason := range []Reason{NotFound, Expired, NotYet, Disabled, HourLimit, DayLimit, Exhausted, ServerError, TargetDown} {
			txt, ok := c.reasons[reason]
			assert.True(t, ok, "%s: %s", lang, reason)
			assert.NotEmpty(t, txt.Title, "%s: %s", lang, reason)
			assert.True(t, txt.Lead != "" || txt.Before != "", "%s: %s says something", lang, reason)
			page := Render(reason, at, lang, "https://app.test")
			assert.Contains(t, page, `lang="`+lang+`"`)
			assert.Equal(t, txt.Before != "", strings.Contains(page, `<time datetime="2027-01-02T03:04:00Z">`), "%s: %s", lang, reason)
		}
	}
}

func TestAppBase(t *testing.T) {
	t.Setenv("APP_BASE_URL", "")
	assert.Equal(t, "https://short.test", AppBase("https://short.test/"))
	t.Setenv("APP_BASE_URL", " https://app.test/ ,https://b.test")
	assert.Equal(t, "https://app.test", AppBase("https://short.test"))
}

func TestForTargetDown(t *testing.T) {
	r := ForTargetDown(Visitor{Accept: "text/html", AcceptLanguage: "ru"})
	assert.Equal(t, http.StatusServiceUnavailable, r.Status)
	assert.Equal(t, "300", r.Headers["Retry-After"])
	assert.Contains(t, r.Body, "Страница временно недоступна")
	r = ForTargetDown(Visitor{Accept: "application/json"})
	assert.Equal(t, http.StatusServiceUnavailable, r.Status)
	assert.JSONEq(t, `{"error":"the link's destination is temporarily unavailable"}`, r.Body)
	assert.Equal(t, "300", r.Headers["Retry-After"])
}
