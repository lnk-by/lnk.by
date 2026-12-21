package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/organization"
	testdb "github.com/lnk.by/shared/test/db"
)

// The redirect lambda renders a link's custom password page through the same gate as the server
// (docs/LINK_PASSWORD.md, "Custom password page"). Reuses the linkPassword* helpers and their lazy DB.
func TestLinkPasswordRedirectCustomPage(t *testing.T) {
	linkPasswordEnsureDB(t)
	t.Setenv("SESSION_SECRET", "redirect-test-secret")
	linkPasswordStats(t)

	tables := []string{"organization", "landingpage", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"PwPageLambda"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := organization.SetPlan(ctx, org.ID, 1); err != nil {
			t.Fatal(err)
		}
		page, err := service.Parse[*landingpage.LandingPage](ctx, []byte(`{"name":"Vault","template":"password","configuration":{"headline":"Lambda vault","logo":"/landingpages/images/o/l.png"}}`))
		if err != nil {
			t.Fatal(err)
		}
		page.SetOwner(&org.ID, nil)
		created, err := service.CreateRecord(ctx, landingpage.CreateSQL, page, 0)
		if err != nil {
			t.Fatal(err)
		}
		key := linkPasswordCreate(t, org.ID, `{"target":"`+linkPasswordSecretTarget+`","password":"letmein","utmPassthrough":"on","passwordPageId":"`+created.ID.String()+`"}`)

		withQuery := func(req events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPRequest {
			req.RawQueryString = "utm_source=mail"
			return req
		}

		t.Run("GET renders the custom page", func(t *testing.T) {
			resp := linkPasswordDo(t, withQuery(linkPasswordReq(key, "10.1.0.1", nil)))
			linkPasswordIsForm(t, resp, http.StatusOK)
			if !strings.Contains(resp.Body, "Lambda vault") || strings.Contains(resp.Body, "action=") {
				t.Errorf("custom page: %q", resp.Body)
			}
			if resp.Headers["Cache-Control"] != "no-store" {
				t.Errorf("Cache-Control = %q", resp.Headers["Cache-Control"])
			}
		})

		t.Run("a wrong password shows the error inside the custom page", func(t *testing.T) {
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.1.0.2", linkPasswordPtr("nope-nope")))
			linkPasswordIsForm(t, resp, http.StatusForbidden)
			if !strings.Contains(resp.Body, "Lambda vault") || !strings.Contains(resp.Body, "Wrong password") {
				t.Errorf("wrong password page: %q", resp.Body)
			}
		})

		t.Run("throttled shows the retry time inside the custom page", func(t *testing.T) {
			for i := 0; i < 10; i++ {
				linkPasswordDo(t, linkPasswordReq(key, "10.1.0.3", linkPasswordPtr("wrong-guess")))
			}
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.1.0.3", linkPasswordPtr("letmein")))
			linkPasswordIsForm(t, resp, http.StatusTooManyRequests)
			if !strings.Contains(resp.Body, "Lambda vault") || !strings.Contains(resp.Body, "Too many attempts. Try again in") {
				t.Errorf("throttled page: %q", resp.Body)
			}
		})

		t.Run("a crawler gets the page's heading and logo, not the target", func(t *testing.T) {
			req := linkPasswordReq(key, "10.1.0.4", nil)
			req.Headers["user-agent"] = "WhatsApp/2.23.20.0 A"
			resp := linkPasswordDo(t, req)
			if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Body, `content="Lambda vault"`) ||
				!strings.Contains(resp.Body, "https://lnk.test/landingpages/images/o/l.png") ||
				strings.Contains(resp.Body, "secret.example") || strings.Contains(resp.Body, `name="password"`) {
				t.Errorf("crawler: %d %q", resp.StatusCode, resp.Body)
			}
		})

		t.Run("the click's utm_* survive the POST", func(t *testing.T) {
			resp := linkPasswordDo(t, withQuery(linkPasswordReq(key, "10.1.0.5", linkPasswordPtr("letmein"))))
			if resp.StatusCode != http.StatusSeeOther || resp.Headers["Location"] != linkPasswordSecretTarget+"?utm_source=mail" {
				t.Errorf("unlock: %d %v", resp.StatusCode, resp.Headers)
			}
		})

		t.Run("a deleted page falls back to the built-in form", func(t *testing.T) {
			conn, err := db.Get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, err = conn.Exec(ctx, "DELETE FROM landingpage WHERE id = $1", created.ID)
			conn.Release()
			if err != nil {
				t.Fatal(err)
			}
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.1.0.6", nil))
			linkPasswordIsForm(t, resp, http.StatusOK)
			if strings.Contains(resp.Body, "Lambda vault") || !strings.Contains(resp.Body, "Password required") {
				t.Errorf("fallback: %q", resp.Body)
			}
		})
	})
}
