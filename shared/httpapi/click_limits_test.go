package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// Click limits end to end: bots pass and never use a limit up, humans do; a used-up link answers 429 to
// everyone (bots too) in the visitor's language; /stats/totals reports the use (human clicks), on every plan.
func TestClickLimits(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "campaign", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@limits.test")
		org := createOrg(t, alice, "LimitsCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/l", "totalLimit": 2, "hourlyLimit": 5})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		status, su = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/free"})
		require.Equal(t, http.StatusCreated, status)
		unlimited := su["key"].(string)
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/neg", "dailyLimit": -3})
		assert.Equal(t, http.StatusBadRequest, status, "a negative limit is refused")

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func(ua, lang string) (int, string, string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", ua)
			if lang != "" {
				req.Header.Set("Accept-Language", lang)
			}
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(resp.Body)
			var body map[string]string
			_ = json.Unmarshal(b, &body)
			return resp.StatusCode, body["error"], resp.Header.Get("Retry-After")
		}
		limits := func() map[string]any {
			t.Helper()
			status, body := do(t, http.MethodGet, "/stats/totals", alice, org, nil)
			require.Equal(t, http.StatusOK, status)
			return body["limits"].(map[string]any)
		}
		chrome := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
		bot := "Googlebot/2.1 (+http://www.google.com/bot.html)"

		// declared crawlers, link-preview fetchers, scripts and an empty User-Agent are all bots (botua.IsBot)
		for _, ua := range []string{bot, "WhatsApp/2.23.20.0", "curl/8.4.0", "python-requests/2.31.0", ""} {
			status, _, _ := click(ua, "")
			assert.Equal(t, http.StatusFound, status, "bots pass while humans have clicks left: %q", ua)
		}
		assert.Equal(t, map[string]any{key: map[string]any{
			"total": map[string]any{"used": float64(0), "limit": float64(2)},
			"hour":  map[string]any{"used": float64(0), "limit": float64(5)},
		}}, limits(), "bots use up nothing; links without limits aren't listed")
		assert.NotContains(t, limits(), unlimited)

		for i := 0; i < 2; i++ {
			status, _, _ := click(chrome, "")
			assert.Equal(t, http.StatusFound, status)
		}
		usage := limits()[key].(map[string]any)
		assert.Equal(t, map[string]any{"used": float64(2), "limit": float64(2)}, usage["total"])
		assert.Equal(t, map[string]any{"used": float64(2), "limit": float64(5)}, usage["hour"])

		status, msg, retry := click(chrome, "")
		assert.Equal(t, http.StatusTooManyRequests, status)
		assert.Equal(t, "Total limit of this URL is exceeded", msg)
		assert.Empty(t, retry, "a lifetime total never resets: no Retry-After")
		status, _, _ = click(bot, "")
		assert.Equal(t, http.StatusTooManyRequests, status, "used up by humans: bots are refused too")
		_, msg, _ = click(chrome, "ru-RU,ru;q=0.9,en;q=0.5")
		assert.Equal(t, "Лимит переходов по этой ссылке исчерпан", msg)

		// a plan without stats still sees its links' limit use (it is the link's setting, not a statistic)
		root := login(t, "root@test.io")
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"statsLevel": 0})
		require.Equal(t, http.StatusOK, status)
		status, body := do(t, http.MethodGet, "/stats/totals", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, body["totals"])
		assert.NotContains(t, body, "hour", "no hourly stats on this plan…")
		assert.Equal(t, map[string]any{"used": float64(2), "limit": float64(5)}, body["limits"].(map[string]any)[key].(map[string]any)["hour"],
			"…but the hourly limit's use is still there")
	})
}

// A link whose total is nearly used up by archived (dropped months') human clicks: the redirect counts
// only what is left of the cap after them, so one more human click goes through and the next is refused;
// archived bot clicks never count.
func TestClickLimitWithArchivedClicks(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "campaign", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@archived-limits.test")
		org := createOrg(t, alice, "ArchivedLimitsCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": "https://example.com/a", "totalLimit": 5})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		// 4 archived human clicks and 6 archived bot clicks
		sqlExec(t, "UPDATE shorturl SET archived_clicks = 10, archived_bot_clicks = 6 WHERE key = $1", key)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		click := func() (int, string) {
			t.Helper()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key, nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			return resp.StatusCode, resp.Header.Get("Location")
		}
		status, location := click()
		assert.Equal(t, http.StatusFound, status, "4 of 5 used: one click left")
		assert.Equal(t, "https://example.com/a", location)
		status, _ = click()
		assert.Equal(t, http.StatusTooManyRequests, status, "the total is used up")
		status, _ = click()
		assert.Equal(t, http.StatusTooManyRequests, status, "and stays used up")
	})
}
