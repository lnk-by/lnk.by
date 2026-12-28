package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/routing"
	"github.com/lnk.by/shared/service/stats"
	testdb "github.com/lnk.by/shared/test/db"
)

// The rnd traffic split and flow recording through the redirect lambda (docs/FLOWS.md): the lambda reads
// the lnk_v visitor cookie from API Gateway's split cookie list (or a raw Cookie header), sets it only when
// a split router was evaluated for a visitor that had none, and sends the router hops and page tag in the
// stats event, exactly as the standalone redirect records them. The stats invoke goes to a local sink,
// never AWS.

const splitBrowserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// splitStatsSink stands in for the aws_stats_record lambda: it records each async Invoke's payload.
type splitStatsSink struct {
	mu     sync.Mutex
	events []stats.Event
}

func (s *splitStatsSink) last(t *testing.T) stats.Event {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.NotEmpty(t, s.events, "no stats event was sent")
	return s.events[len(s.events)-1]
}

// splitUseStatsSink points lambdaClient at a local fake Lambda endpoint for the test's duration.
func splitUseStatsSink(t *testing.T) *splitStatsSink {
	t.Helper()
	sink := &splitStatsSink{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/functions/aws_stats_record/invocations") {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var ev stats.Event
		if err := json.Unmarshal(body, &ev); err != nil {
			t.Errorf("stats payload is not an Event: %v", err)
		}
		sink.mu.Lock()
		sink.events = append(sink.events, ev)
		sink.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	prev := lambdaClient
	lambdaClient = lambdasdk.New(lambdasdk.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(srv.URL),
		Credentials:  aws.AnonymousCredentials{},
	})
	t.Cleanup(func() {
		lambdaClient = prev
		srv.Close()
	})
	return sink
}

func splitExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	require.NoError(t, db.BulkExec(t.Context(), []db.Stmt{{SQL: sql, Args: args}}), sql)
}

// splitRouter creates an auto router owned by org whose branches are (label, condition, target key).
func splitRouter(t *testing.T, org uuid.UUID, branches ...[3]string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	splitExec(t, `INSERT INTO router (id, name, mode, organization_id, status) VALUES ($1, 'R', 'auto', $2, 'active')`, id, org)
	for i, b := range branches {
		splitExec(t, `INSERT INTO router_branch (id, router_id, position, label, condition_cel, target_key) VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)`,
			uuid.Must(uuid.NewV4()), id, i, b[0], b[1], b[2])
	}
	return id
}

func splitLink(t *testing.T, org uuid.UUID, key, target string, router *uuid.UUID) {
	t.Helper()
	splitExec(t, `INSERT INTO shorturl (key, target, organization_id, status, router_id) VALUES ($1, $2, $3, 'active', $4)`, key, target, org, router)
}

func splitVisit(t *testing.T, key string, cookies []string, cookieHeader string) events.APIGatewayV2HTTPResponse {
	t.Helper()
	return splitVisitQuery(t, key, nil, cookies, cookieHeader)
}

func splitVisitQuery(t *testing.T, key string, query map[string]string, cookies []string, cookieHeader string) events.APIGatewayV2HTTPResponse {
	t.Helper()
	req := events.APIGatewayV2HTTPRequest{
		QueryStringParameters: query,
		RawPath:        "/" + key,
		PathParameters: map[string]string{service.IdParam: key},
		Headers:        map[string]string{"user-agent": splitBrowserUA, "host": "lnk.test"},
		Cookies:        cookies,
	}
	if cookieHeader != "" {
		req.Headers["cookie"] = cookieHeader
	}
	req.RequestContext.HTTP.SourceIP = "203.0.113.7"
	req.RequestContext.DomainName = "lnk.test"
	resp, err := redirect(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, http.StatusMovedPermanently, resp.StatusCode, resp.Body)
	return resp
}

// splitSetVisitor returns the lnk_v value of the response's Set-Cookie ("" if none), checking its flags.
func splitSetVisitor(t *testing.T, resp events.APIGatewayV2HTTPResponse) string {
	t.Helper()
	var got string
	for _, raw := range resp.Cookies {
		c, err := http.ParseSetCookie(raw)
		require.NoError(t, err, raw)
		if c.Name != routing.VisitorCookie {
			continue
		}
		assert.True(t, c.HttpOnly && c.Secure && c.SameSite == http.SameSiteLaxMode && c.Path == "/" && c.MaxAge > 300*24*3600, "visitor cookie flags: %q", raw)
		got = c.Value
	}
	return got
}

// splitFixture is the routers and links the split tests visit.
type splitFixture struct {
	org, split, fixed, chain, toPage, page, toSecret uuid.UUID
}

func newSplitFixture(t *testing.T) splitFixture {
	t.Helper()
	var f splitFixture
	f.org = uuid.Must(uuid.NewV4())
	splitExec(t, `INSERT INTO organization (id, name, status) VALUES ($1, 'SplitOrg', 'active')`, f.org)
	splitLink(t, f.org, "spa", "https://a.example/", nil)
	splitLink(t, f.org, "spb", "https://b.example/", nil)
	splitLink(t, f.org, "spplain", "https://plain.example/", nil)

	// split: A for rnd < 0.5, else B (an always-true second branch)
	f.split = splitRouter(t, f.org, [3]string{"A", "rnd < 0.5", "spa"}, [3]string{"B", "rnd < 1.0", "spb"})
	splitLink(t, f.org, "spsplit", "https://unused.example/", &f.split)
	// no rnd: an unconditional single branch
	f.fixed = splitRouter(t, f.org, [3]string{"Only", "", "spb"})
	splitLink(t, f.org, "spfixed", "https://unused.example/", &f.fixed)
	// a chain: entry → chain router → spchain2 → split router → A/B
	splitLink(t, f.org, "spchain2", "https://unused2.example/", &f.split)
	f.chain = splitRouter(t, f.org, [3]string{"Hop", "", "spchain2"})
	splitLink(t, f.org, "spchain", "https://unused.example/", &f.chain)

	// a router whose branch is a landing-page link: the page gets ?s=<the picked link>
	f.page = uuid.Must(uuid.NewV4())
	splitExec(t, `INSERT INTO landingpage (id, name, template, style, organization_id, status) VALUES ($1, 'P', 'links', 'default', $2, 'active')`, f.page, f.org)
	splitExec(t, `INSERT INTO shorturl (key, target, organization_id, status, landing_page_id) VALUES ('sppage', 'https://unused.example/', $1, 'active', $2)`, f.org, f.page)
	f.toPage = splitRouter(t, f.org, [3]string{"Page", "", "sppage"})
	splitLink(t, f.org, "sptopage", "https://unused.example/", &f.toPage)

	// a router whose branch is password-protected: the visitor goes to /go/<key>
	splitExec(t, `INSERT INTO shorturl (key, target, organization_id, status, password_hash) VALUES ('spsecret', 'https://secret.example/', $1, 'active', 'x')`, f.org)
	f.toSecret = splitRouter(t, f.org, [3]string{"Secret", "", "spsecret"})
	splitLink(t, f.org, "sptosecret", "https://unused.example/", &f.toSecret)
	return f
}

// branchOf is where the split router sends a visitor.
func (f splitFixture) branchOf(visitor string) (loc, label, key string) {
	if routing.RndFor(visitor, f.split.String()) < 0.5 {
		return "https://a.example/", "A", "spa"
	}
	return "https://b.example/", "B", "spb"
}

var splitTables = []string{"organization", "shorturl", "router", "router_branch", "landingpage", "click_event"}

func TestSplitRedirect(t *testing.T) {
	sink := splitUseStatsSink(t)
	testdb.WithTables(t, splitTables, func() {
		f := newSplitFixture(t)

		t.Run("fresh visitor gets a cookie and the branch its rnd picks", func(t *testing.T) {
			seen := map[string]int{}
			for i := 0; i < 40; i++ {
				resp := splitVisit(t, "spsplit", nil, "")
				visitor := splitSetVisitor(t, resp)
				require.True(t, routing.ValidVisitorID(visitor), "a split router must set a valid lnk_v cookie, got %q", visitor)
				wantLoc, wantLabel, wantKey := f.branchOf(visitor)
				require.Equal(t, wantLoc, resp.Headers["Location"], "visitor %s", visitor)
				seen[wantLabel]++

				ev := sink.last(t)
				assert.Equal(t, "spsplit", ev.Key)
				require.NotNil(t, ev.ToRouter)
				assert.Equal(t, f.split, *ev.ToRouter)
				assert.Equal(t, []stats.Hop{{Router: f.split, Key: wantKey, Label: wantLabel}}, ev.Hops)
			}
			assert.Positive(t, seen["A"], "40 fresh visitors should land on both branches")
			assert.Positive(t, seen["B"], "40 fresh visitors should land on both branches")
		})

		t.Run("returning visitor is sticky and not re-issued a cookie", func(t *testing.T) {
			visitor := routing.NewVisitorID()
			wantLoc, _, _ := f.branchOf(visitor)
			// API Gateway v2 hands cookies over as a list…
			for i := 0; i < 3; i++ {
				resp := splitVisit(t, "spsplit", []string{"other=1", routing.VisitorCookie + "=" + visitor}, "")
				assert.Equal(t, wantLoc, resp.Headers["Location"])
				assert.Empty(t, splitSetVisitor(t, resp), "a visitor with lnk_v must not get a new one")
			}
			// …but a raw Cookie header is honoured too
			resp := splitVisit(t, "spsplit", nil, "x=y; "+routing.VisitorCookie+"="+visitor)
			assert.Equal(t, wantLoc, resp.Headers["Location"])
			assert.Empty(t, resp.Cookies)
		})

		t.Run("a forged lnk_v is ignored and replaced", func(t *testing.T) {
			resp := splitVisit(t, "spsplit", []string{routing.VisitorCookie + "=not-ours"}, "")
			visitor := splitSetVisitor(t, resp)
			require.True(t, routing.ValidVisitorID(visitor), "expected a fresh visitor cookie, got %q", visitor)
			wantLoc, _, _ := f.branchOf(visitor)
			assert.Equal(t, wantLoc, resp.Headers["Location"])
		})

		t.Run("a router without rnd sets no cookie", func(t *testing.T) {
			resp := splitVisit(t, "spfixed", nil, "")
			assert.Equal(t, "https://b.example/", resp.Headers["Location"])
			assert.Empty(t, resp.Cookies, "no split, no cookie")
			assert.Equal(t, []stats.Hop{{Router: f.fixed, Key: "spb", Label: "Only"}}, sink.last(t).Hops)
		})

		t.Run("a link without a router sets no cookie", func(t *testing.T) {
			resp := splitVisit(t, "spplain", nil, "")
			assert.Equal(t, "https://plain.example/", resp.Headers["Location"])
			assert.Empty(t, resp.Cookies)
			ev := sink.last(t)
			assert.Equal(t, "spplain", ev.Key)
			assert.Nil(t, ev.ToRouter)
			assert.Empty(t, ev.Hops)
		})

		t.Run("a branch to a landing-page link carries the picked key", func(t *testing.T) {
			resp := splitVisit(t, "sptopage", nil, "")
			assert.Equal(t, "/landingpages/pages/"+f.page.String()+".html?s=sppage", resp.Headers["Location"])
			ev := sink.last(t)
			require.Len(t, ev.Hops, 1)
			assert.Equal(t, "sppage", ev.Hops[0].Key)
			require.NotNil(t, ev.Hops[0].ToPage, "the hop's row opened the page")
			assert.Equal(t, f.page, *ev.Hops[0].ToPage)
			assert.Nil(t, ev.ToPage)
		})

		t.Run("a chain of routers reaches the split, sticky per visitor", func(t *testing.T) {
			visitor := routing.NewVisitorID()
			wantLoc, _, _ := f.branchOf(visitor)
			resp := splitVisit(t, "spchain", []string{routing.VisitorCookie + "=" + visitor}, "")
			assert.Equal(t, wantLoc, resp.Headers["Location"])
			assert.Empty(t, resp.Cookies)
			_, wantLabel, wantKey := f.branchOf(visitor)
			split := f.split
			assert.Equal(t, []stats.Hop{{Router: f.chain, Key: "spchain2", Label: "Hop", ToRouter: &split}, {Router: f.split, Key: wantKey, Label: wantLabel}},
				sink.last(t).Hops, "every hop in order; the middle link went through the split router")
		})

		t.Run("a protected branch is a protected hop", func(t *testing.T) {
			resp := splitVisit(t, "sptosecret", nil, "")
			assert.Equal(t, "/go/spsecret", resp.Headers["Location"])
			assert.Equal(t, []stats.Hop{{Router: f.toSecret, Key: "spsecret", Label: "Secret", Protected: true}}, sink.last(t).Hops)
		})

		t.Run("a page's tag and a page link travel in the event", func(t *testing.T) {
			resp := splitVisitQuery(t, "spplain", map[string]string{"from": "p." + f.page.String()}, nil, "")
			assert.Equal(t, "https://plain.example/", resp.Headers["Location"], "the tag is not forwarded")
			ev := sink.last(t)
			require.NotNil(t, ev.FromPage)
			assert.Equal(t, f.page, *ev.FromPage)

			splitVisit(t, "sppage", nil, "")
			ev = sink.last(t)
			require.NotNil(t, ev.ToPage)
			assert.Equal(t, f.page, *ev.ToPage)
		})
	})
}
