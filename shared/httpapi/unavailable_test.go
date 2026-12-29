package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

type unavailableResult struct {
	status int
	header http.Header
	body   string
}

// unavailableVisit opens /go/key as a browser (accept = browserAccept) or an API client (accept = "").
func unavailableVisit(t *testing.T, key, accept, lang string) unavailableResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
	require.NoError(t, err)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return unavailableResult{status: resp.StatusCode, header: resp.Header, body: string(b)}
}

func assertVisitorPage(t *testing.T, r unavailableResult, status int, title string) {
	t.Helper()
	assert.Equal(t, status, r.status)
	assert.Equal(t, "text/html; charset=utf-8", r.header.Get("Content-Type"))
	assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
	assert.Contains(t, r.body, `<meta name="robots" content="noindex">`)
	assert.Contains(t, r.body, "<h1>"+title+"</h1>")
	assert.NotContains(t, r.body, "example.com", "the target never shows")
	assert.NotContains(t, r.body, "UnavailCorp", "the owner never shows")
}

// A short link that can't redirect: a browser gets a page saying why, with the same status as before
// (404 / 429 + Retry-After); an API client keeps the JSON it always got. A working redirect is unchanged
// and pays no extra query: the classifying lookup (shorturl.LookupState) runs only on the failure path.
func TestRedirectVisitorPage(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "campaign", "click_event"}
	testdb.WithTables(t, tables, func() {
		t.Setenv("APP_BASE_URL", "https://app.example.test, https://other.example.test")
		alice := login(t, "alice@unavail.test")
		org := createOrg(t, alice, "UnavailCorp")
		create := func(body map[string]any) string {
			t.Helper()
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, body)
			require.Equal(t, http.StatusCreated, status, "%v", su)
			return su["key"].(string)
		}
		now := time.Now().UTC()

		t.Run("unknown code", func(t *testing.T) {
			r := unavailableVisit(t, "no-such-code", browserAccept, "")
			assertVisitorPage(t, r, http.StatusNotFound, "Link not found")
			assert.Contains(t, r.body, `<html lang="en" dir="ltr">`)
			assert.Contains(t, r.body, `<a href="https://app.example.test">lnk.by</a>`, "the footer links to APP_BASE_URL's first entry")

			r = unavailableVisit(t, "no-such-code", "", "")
			assert.Equal(t, http.StatusNotFound, r.status)
			assert.Equal(t, "application/json", r.header.Get("Content-Type"))
			assert.Contains(t, r.body, `"error"`)
			r = unavailableVisit(t, "no-such-code", "application/json", "")
			assert.Equal(t, "application/json", r.header.Get("Content-Type"), "only an Accept naming text/html gets the page")
		})

		t.Run("expired", func(t *testing.T) {
			key := create(map[string]any{"target": "https://example.com/old",
				"validFrom": now.Add(-2 * time.Hour).Format(time.RFC3339), "validUntil": now.Add(-time.Hour).Format(time.RFC3339)})
			assertVisitorPage(t, unavailableVisit(t, key, browserAccept, ""), http.StatusNotFound, "This link has expired")
			r := unavailableVisit(t, key, "", "")
			assert.Equal(t, http.StatusNotFound, r.status)
			assert.Contains(t, r.body, `"error"`)
		})

		t.Run("not active yet shows when it starts", func(t *testing.T) {
			from := now.Add(48 * time.Hour).Truncate(time.Second)
			key := create(map[string]any{"target": "https://example.com/soon",
				"validFrom": from.Format(time.RFC3339), "validUntil": now.Add(72 * time.Hour).Format(time.RFC3339)})
			r := unavailableVisit(t, key, browserAccept, "")
			assertVisitorPage(t, r, http.StatusNotFound, "This link isn&#39;t active yet")
			assert.Contains(t, r.body, `<time datetime="`+from.Format(time.RFC3339)+`">`+from.Format("2006-01-02 15:04")+` UTC</time>`)
			assert.Contains(t, r.body, "Intl.DateTimeFormat", "formatted in the visitor's time zone")
		})

		t.Run("turned off", func(t *testing.T) {
			key := create(map[string]any{"target": "https://example.com/bad"})
			conn, err := db.Get(context.Background())
			require.NoError(t, err)
			_, err = conn.Exec(context.Background(), "UPDATE shorturl SET status = 'cancelled' WHERE key = $1", key)
			conn.Release()
			require.NoError(t, err)
			assertVisitorPage(t, unavailableVisit(t, key, browserAccept, ""), http.StatusNotFound, "This link is unavailable")
		})

		t.Run("hourly limit: until the next hour", func(t *testing.T) {
			key := create(map[string]any{"target": "https://example.com/h", "hourlyLimit": 1})
			require.Equal(t, http.StatusFound, unavailableVisit(t, key, browserAccept, "").status, "a working redirect is unchanged")
			r := unavailableVisit(t, key, browserAccept, "")
			assertVisitorPage(t, r, http.StatusTooManyRequests, "This link has reached its hourly click limit")
			assert.NotEmpty(t, r.header.Get("Retry-After"))
			reset := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
			assert.Contains(t, r.body, `It will work again at <time datetime="`+reset.Format(time.RFC3339)+`">`)

			r = unavailableVisit(t, key, "", "")
			assert.Equal(t, http.StatusTooManyRequests, r.status)
			assert.NotEmpty(t, r.header.Get("Retry-After"))
			assert.JSONEq(t, `{"error":"Hourly limit of this URL is exceeded. Try again at the beginning of the next hour"}`, r.body)
		})

		t.Run("lifetime limit", func(t *testing.T) {
			key := create(map[string]any{"target": "https://example.com/t", "totalLimit": 1})
			require.Equal(t, http.StatusFound, unavailableVisit(t, key, browserAccept, "").status)
			r := unavailableVisit(t, key, browserAccept, "")
			assertVisitorPage(t, r, http.StatusTooManyRequests, "This link has reached its click limit")
			assert.Empty(t, r.header.Get("Retry-After"), "a lifetime total never resets")
			assert.NotContains(t, r.body, "<time")

			r = unavailableVisit(t, key, browserAccept, "he-IL,he;q=0.9")
			assert.Equal(t, http.StatusTooManyRequests, r.status)
			assert.Contains(t, r.body, `<html lang="he" dir="rtl">`)
			assert.Contains(t, r.body, "הקישור הגיע למכסת הכניסות")
			r = unavailableVisit(t, key, browserAccept, "ru")
			assert.Contains(t, r.body, `<html lang="ru" dir="ltr">`)
			assert.True(t, strings.Contains(r.body, "Лимит переходов по ссылке исчерпан"))
		})
	})
}
