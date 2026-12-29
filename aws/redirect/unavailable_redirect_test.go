package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/organization"
	testdb "github.com/lnk.by/shared/test/db"
)

// The redirect lambda answers a link that can't redirect exactly like the standalone server
// (shared/service/unavailable): a browser gets the visitor page, an API client today's JSON.
func TestRedirectLambdaVisitorPage(t *testing.T) {
	linkPasswordEnsureDB(t)
	linkPasswordStats(t)
	t.Setenv("APP_BASE_URL", "")

	tables := []string{"organization", "landingpage", "shorturl", "link_preview", "click_event"}
	testdb.WithTables(t, tables, func() {
		org, err := service.Create(context.Background(), organization.CreateSQL, []byte(`{"name":"UnavailLambda"}`))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		expired := linkPasswordCreate(t, org.ID, `{"target":"https://example.com/old","validFrom":"`+
			now.Add(-2*time.Hour).Format(time.RFC3339)+`","validUntil":"`+now.Add(-time.Hour).Format(time.RFC3339)+`"}`)
		limited := linkPasswordCreate(t, org.ID, `{"target":"https://example.com/t","totalLimit":1}`)

		visit := func(key, accept string) (int, map[string]string, string) {
			t.Helper()
			req := linkPasswordReq(key, "10.1.0.1", nil)
			if accept != "" {
				req.Headers["accept"] = accept
			}
			resp := linkPasswordDo(t, req)
			return resp.StatusCode, resp.Headers, resp.Body
		}
		const browser = "text/html,application/xhtml+xml,*/*;q=0.8"

		status, h, body := visit("no-such-code", browser)
		if status != http.StatusNotFound || h["Content-Type"] != "text/html; charset=utf-8" || h["Cache-Control"] != "no-store" ||
			!strings.Contains(body, "<h1>Link not found</h1>") || !strings.Contains(body, `<a href="https://lnk.test">lnk.by</a>`) {
			t.Errorf("unknown, browser: %d %v %q", status, h, body)
		}
		status, h, body = visit("no-such-code", "")
		if status != http.StatusNotFound || h["Content-Type"] != "application/json" || !strings.Contains(body, `"error"`) {
			t.Errorf("unknown, API client: %d %v %q", status, h, body)
		}
		status, _, body = visit(expired, browser)
		if status != http.StatusNotFound || !strings.Contains(body, "This link has expired") || strings.Contains(body, "example.com") {
			t.Errorf("expired, browser: %d %q", status, body)
		}
		// the lambda's clicks are recorded by the stats lambda (stubbed here): use the only one up directly
		conn, err := db.Get(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, err = conn.Exec(context.Background(), "UPDATE shorturl SET archived_clicks = 1 WHERE key = $1", limited)
		conn.Release()
		if err != nil {
			t.Fatal(err)
		}
		status, h, body = visit(limited, browser)
		if status != http.StatusTooManyRequests || h["Retry-After"] != "" || !strings.Contains(body, "This link has reached its click limit") {
			t.Errorf("total limit, browser: %d %v %q", status, h, body)
		}
		status, _, body = visit(limited, "")
		if status != http.StatusTooManyRequests || body != `{"error":"Total limit of this URL is exceeded"}` {
			t.Errorf("total limit, API client: %d %q", status, body)
		}
	})
}
