package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/shorturl"
	testdb "github.com/lnk.by/shared/test/db"
)

// The redirect lambda's password gate, end to end against an embedded Postgres: the handler is called
// directly with API Gateway v2 events. The stats lambda client is pointed at a local httptest server
// (no AWS call), which also tells whether a click was counted. Helpers are prefixed linkPassword* so
// other branches' aws/redirect tests can't collide with them.

const linkPasswordSecretTarget = "https://secret.example/doc"

// linkPasswordStats replaces the stats lambda client with one that talks to a local server and
// returns a counter of the invocations it received.
func linkPasswordStats(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	prev := lambdaClient
	lambdaClient = lambdasdk.New(lambdasdk.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(srv.URL),
		Credentials:  aws.AnonymousCredentials{},
	})
	t.Cleanup(func() { lambdaClient = prev })
	return &n
}

// linkPasswordReq builds a GET (password == nil) or a form POST of password to the link key.
func linkPasswordReq(key, ip string, password *string, cookies ...string) events.APIGatewayV2HTTPRequest {
	req := events.APIGatewayV2HTTPRequest{
		RawPath:        "/" + key,
		PathParameters: map[string]string{service.IdParam: key},
		Headers:        map[string]string{"user-agent": "Mozilla/5.0", "host": "lnk.test"},
		Cookies:        cookies,
	}
	req.RequestContext.HTTP.Method = http.MethodGet
	req.RequestContext.HTTP.SourceIP = ip
	req.RequestContext.DomainName = "lnk.test"
	if password != nil {
		req.RequestContext.HTTP.Method = http.MethodPost
		req.Body = neturl.Values{linkpassword.FormField: {*password}}.Encode()
	}
	return req
}

func linkPasswordDo(t *testing.T, req events.APIGatewayV2HTTPRequest) events.APIGatewayV2HTTPResponse {
	t.Helper()
	resp, err := redirect(context.Background(), req)
	if err != nil {
		t.Fatalf("redirect: %v", err)
	}
	return resp
}

func linkPasswordPtr(s string) *string { return &s }

// linkPasswordCreate creates a link in an org on a plan with link passwords.
func linkPasswordCreate(t *testing.T, orgID uuid.UUID, body string) string {
	t.Helper()
	u, err := shorturl.CreateShortURL(context.Background(), []byte(body), &orgID, nil)
	if err != nil {
		t.Fatalf("create short URL %s: %v", body, err)
	}
	return u.Key
}

// linkPasswordUnlockCookie returns the "name=value" of the unlock cookie set by resp.
func linkPasswordUnlockCookie(t *testing.T, key string, resp events.APIGatewayV2HTTPResponse) string {
	t.Helper()
	if len(resp.Cookies) != 1 {
		t.Fatalf("want exactly one Set-Cookie, got %v", resp.Cookies)
	}
	c, err := http.ParseSetCookie(resp.Cookies[0])
	if err != nil {
		t.Fatalf("parse Set-Cookie %q: %v", resp.Cookies[0], err)
	}
	if c.Name != linkpassword.CookieName(key) || !c.HttpOnly || !c.Secure || c.Path != "/" {
		t.Errorf("unexpected unlock cookie %+v", c)
	}
	return c.Name + "=" + c.Value
}

func linkPasswordIsForm(t *testing.T, resp events.APIGatewayV2HTTPResponse, wantStatus int) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Errorf("status = %d, want %d (body %q)", resp.StatusCode, wantStatus, resp.Body)
	}
	if !strings.Contains(resp.Body, `name="password"`) {
		t.Errorf("want the password form, got %q", resp.Body)
	}
	if strings.Contains(resp.Body, "secret.example") || resp.Headers["Location"] != "" {
		t.Errorf("the target leaked: headers %v body %q", resp.Headers, resp.Body)
	}
}

// linkPasswordDBUp reports whether the shared DB pool is initialised and reachable (db.Get panics on
// a nil pool, hence the recover).
func linkPasswordDBUp() (up bool) {
	defer func() {
		if recover() != nil {
			up = false
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := db.Get(ctx)
	if err != nil {
		return false
	}
	conn.Release()
	return true
}

// linkPasswordEnsureDB reuses an embedded Postgres a package TestMain (another feature's tests) may
// already have started, and otherwise starts one for this test only. Deliberately no TestMain here:
// a second one in package main wouldn't compile after merging the branches.
func linkPasswordEnsureDB(t *testing.T) {
	t.Helper()
	if linkPasswordDBUp() {
		return
	}
	t.Cleanup(testdb.Start(context.Background()))
}

func TestLinkPasswordRedirectGate(t *testing.T) {
	linkPasswordEnsureDB(t)
	t.Setenv("SESSION_SECRET", "redirect-test-secret")
	clicks := linkPasswordStats(t)

	tables := []string{"organization", "landingpage", "shorturl", "link_preview", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"PwLambda"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := organization.SetPlan(ctx, org.ID, 1); err != nil {
			t.Fatal(err)
		}
		key := linkPasswordCreate(t, org.ID, `{"target":"`+linkPasswordSecretTarget+`","password":"letmein"}`)

		t.Run("GET shows the form, no target, no click", func(t *testing.T) {
			before := clicks.Load()
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.0.0.1", nil))
			linkPasswordIsForm(t, resp, http.StatusOK)
			if resp.Headers["Cache-Control"] != "no-store" {
				t.Errorf("Cache-Control = %q", resp.Headers["Cache-Control"])
			}
			if clicks.Load() != before {
				t.Error("showing the form counted a click")
			}
		})

		t.Run("a crawler gets the neutral card", func(t *testing.T) {
			req := linkPasswordReq(key, "10.0.0.1", nil)
			req.Headers["user-agent"] = "WhatsApp/2.23.20.0 A"
			resp := linkPasswordDo(t, req)
			if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Body, "Protected link") || strings.Contains(resp.Body, "secret.example") {
				t.Errorf("crawler: %d %q", resp.StatusCode, resp.Body)
			}
		})

		t.Run("wrong password is refused, no click", func(t *testing.T) {
			before := clicks.Load()
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.0.0.2", linkPasswordPtr("nope-nope")))
			linkPasswordIsForm(t, resp, http.StatusForbidden)
			if len(resp.Cookies) != 0 {
				t.Errorf("a wrong password set a cookie: %v", resp.Cookies)
			}
			if clicks.Load() != before {
				t.Error("a wrong password counted a click")
			}
		})

		t.Run("lockout after 10 attempts, even for the right password", func(t *testing.T) {
			const ip = "10.0.0.3"
			for i := 0; i < 10; i++ {
				resp := linkPasswordDo(t, linkPasswordReq(key, ip, linkPasswordPtr("wrong-guess")))
				if resp.StatusCode != http.StatusForbidden {
					t.Fatalf("attempt %d: status %d, want 403", i+1, resp.StatusCode)
				}
			}
			resp := linkPasswordDo(t, linkPasswordReq(key, ip, linkPasswordPtr("letmein")))
			linkPasswordIsForm(t, resp, http.StatusTooManyRequests)
			if resp.Headers["Retry-After"] == "" {
				t.Error("no Retry-After on the lockout")
			}
			if len(resp.Cookies) != 0 {
				t.Error("a locked-out client got unlocked")
			}
			// the limit is per client: another IP may still try
			resp = linkPasswordDo(t, linkPasswordReq(key, "10.0.0.4", linkPasswordPtr("letmein")))
			if resp.StatusCode != http.StatusSeeOther {
				t.Errorf("another client: status %d, want 303", resp.StatusCode)
			}
		})

		t.Run("correct password: 303 to the target with the cookie; the cookie then passes", func(t *testing.T) {
			before := clicks.Load()
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.0.0.5", linkPasswordPtr("letmein")))
			if resp.StatusCode != http.StatusSeeOther || resp.Headers["Location"] != linkPasswordSecretTarget {
				t.Fatalf("unlock: %d %v", resp.StatusCode, resp.Headers)
			}
			if clicks.Load() != before+1 {
				t.Errorf("an unlock should count one click: %d -> %d", before, clicks.Load())
			}
			cookie := linkPasswordUnlockCookie(t, key, resp)

			resp = linkPasswordDo(t, linkPasswordReq(key, "10.0.0.6", nil, "other=1", cookie))
			if resp.StatusCode != http.StatusFound || resp.Headers["Location"] != linkPasswordSecretTarget {
				t.Errorf("with cookie: %d %v, want 302 to the target", resp.StatusCode, resp.Headers)
			}
			if len(resp.Cookies) != 0 {
				t.Errorf("a cookie visit re-set the cookie: %v", resp.Cookies)
			}

			// a cookie for another link doesn't unlock this one; a forged value doesn't either
			other := strings.Replace(cookie, linkpassword.CookieName(key), linkpassword.CookieName(key+"x"), 1)
			linkPasswordIsForm(t, linkPasswordDo(t, linkPasswordReq(key, "10.0.0.6", nil, other)), http.StatusOK)
			forged := linkpassword.CookieName(key) + "=v1.1.9999999999.AAAA"
			linkPasswordIsForm(t, linkPasswordDo(t, linkPasswordReq(key, "10.0.0.6", nil, forged)), http.StatusOK)
		})

		t.Run("a base64-encoded form body works", func(t *testing.T) {
			req := linkPasswordReq(key, "10.0.0.7", linkPasswordPtr("letmein"))
			req.Body = base64.StdEncoding.EncodeToString([]byte(req.Body))
			req.IsBase64Encoded = true
			if resp := linkPasswordDo(t, req); resp.StatusCode != http.StatusSeeOther {
				t.Errorf("status %d, want 303", resp.StatusCode)
			}
		})

		t.Run("changing the password invalidates older cookies", func(t *testing.T) {
			resp := linkPasswordDo(t, linkPasswordReq(key, "10.0.0.8", linkPasswordPtr("letmein")))
			cookie := linkPasswordUnlockCookie(t, key, resp)

			hash, err := linkpassword.Hash("new-secret")
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.Get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// what UpdateSQL does on a password change
			_, err = conn.Exec(ctx, "UPDATE shorturl SET password_hash = $2, password_version = password_version + 1 WHERE key = $1", key, hash)
			conn.Release()
			if err != nil {
				t.Fatal(err)
			}

			linkPasswordIsForm(t, linkPasswordDo(t, linkPasswordReq(key, "10.0.0.8", nil, cookie)), http.StatusOK)
			linkPasswordIsForm(t, linkPasswordDo(t, linkPasswordReq(key, "10.0.0.8", linkPasswordPtr("letmein"))), http.StatusForbidden)
			if resp := linkPasswordDo(t, linkPasswordReq(key, "10.0.0.8", linkPasswordPtr("new-secret"))); resp.StatusCode != http.StatusSeeOther {
				t.Errorf("new password: status %d, want 303", resp.StatusCode)
			}
		})

		t.Run("a landing page link gets the unlock token for its CTA", func(t *testing.T) {
			page, err := service.Parse[*landingpage.LandingPage](ctx, []byte(`{"name":"Promo","template":"landing"}`))
			if err != nil {
				t.Fatal(err)
			}
			page.SetOwner(&org.ID, nil)
			created, err := service.CreateRecord(ctx, landingpage.CreateSQL, page, 0)
			if err != nil {
				t.Fatal(err)
			}
			lpKey := linkPasswordCreate(t, org.ID, `{"target":"https://onward.example","landingPageId":"`+created.ID.String()+`","password":"letmein"}`)

			linkPasswordIsForm(t, linkPasswordDo(t, linkPasswordReq(lpKey, "10.0.0.9", nil)), http.StatusOK)
			resp := linkPasswordDo(t, linkPasswordReq(lpKey, "10.0.0.9", linkPasswordPtr("letmein")))
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("status %d, want 303", resp.StatusCode)
			}
			loc, err := neturl.Parse(resp.Headers["Location"])
			if err != nil {
				t.Fatal(err)
			}
			if loc.Query().Get("s") != lpKey {
				t.Errorf("Location %s lacks s=%s", loc, lpKey)
			}
			if tok := loc.Query().Get("u"); !linkpassword.Verify(tok, lpKey, 0, time.Now()) { // a new link starts at password_version 0
				t.Errorf("Location %s carries no valid unlock token", loc)
			}
		})

		t.Run("an unprotected link is unaffected", func(t *testing.T) {
			plain := linkPasswordCreate(t, org.ID, `{"target":"https://open.example/"}`)
			resp := linkPasswordDo(t, linkPasswordReq(plain, "10.0.0.10", nil))
			if resp.StatusCode != http.StatusMovedPermanently || resp.Headers["Location"] != "https://open.example/" || len(resp.Cookies) != 0 {
				t.Errorf("plain GET: %d %v %v", resp.StatusCode, resp.Headers, resp.Cookies)
			}
			// only a protected link accepts the form POST
			resp = linkPasswordDo(t, linkPasswordReq(plain, "10.0.0.10", linkPasswordPtr("letmein")))
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("plain POST: status %d, want 405", resp.StatusCode)
			}
		})
	})
}
