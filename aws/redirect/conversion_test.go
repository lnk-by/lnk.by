package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/clickid"
	"github.com/lnk.by/shared/service/conversion"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/stats"
	testdb "github.com/lnk.by/shared/test/db"
)

// conversionStats points the stats lambda client at a local server that keeps the events it receives (no AWS
// call), so the test sees what the stats-record lambda would get.
func conversionStats(t *testing.T) func() []stats.Event {
	t.Helper()
	var mu sync.Mutex
	var got []stats.Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var e stats.Event
		if json.Unmarshal(body, &e) == nil {
			mu.Lock()
			got = append(got, e)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	prev := lambdaClient
	lambdaClient = lambdasdk.New(lambdasdk.Options{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), Credentials: aws.AnonymousCredentials{}})
	t.Cleanup(func() { lambdaClient = prev })
	return func() []stats.Event {
		mu.Lock()
		defer mu.Unlock()
		return append([]stats.Event(nil), got...)
	}
}

// On AWS the click id goes to the target and, inside the stats event, to the stats-record lambda.
func TestConversionClickIDOnAWS(t *testing.T) {
	linkPasswordEnsureDB(t)
	events := conversionStats(t)
	tables := []string{"organization", "landingpage", "shorturl", "link_preview", "click_event"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"ConvLambda"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := organization.SetPlan(ctx, org.ID, 1); err != nil {
			t.Fatal(err)
		}
		tracked := linkPasswordCreate(t, org.ID, `{"target":"https://shop.example/p","conversionTracking":"on"}`)
		plain := linkPasswordCreate(t, org.ID, `{"target":"https://shop.example/q"}`)

		resp := linkPasswordDo(t, linkPasswordReq(tracked, "10.1.0.1", nil))
		loc, err := neturl.Parse(resp.Headers["Location"])
		if err != nil {
			t.Fatal(err)
		}
		cid := loc.Query().Get(clickid.Param)
		id, ok := clickid.Parse(cid)
		if !ok {
			t.Fatalf("no click id in %q", resp.Headers["Location"])
		}
		ev := events()
		if len(ev) != 1 || ev[0].ClickID != id {
			t.Fatalf("stats event carries %+v, want click id %d", ev, id)
		}

		// the stats lambda writes it into the click row (what aws/stats/record does with the event)
		if err := stats.Process(ctx, ev[0]); err != nil {
			t.Fatal(err)
		}
		if n := testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE click_id = $1", id); n != 1 {
			t.Errorf("click rows with the id: %d", n)
		}

		// an untracked link, and a bot on a tracked one: no id anywhere
		resp = linkPasswordDo(t, linkPasswordReq(plain, "10.1.0.2", nil))
		if resp.Headers["Location"] != "https://shop.example/q" {
			t.Errorf("untracked: %q", resp.Headers["Location"])
		}
		bot := linkPasswordReq(tracked, "10.1.0.3", nil)
		bot.Headers["user-agent"] = "Googlebot/2.1 (+http://www.google.com/bot.html)"
		resp = linkPasswordDo(t, bot)
		if resp.Headers["Location"] != "https://shop.example/p" {
			t.Errorf("bot: %q", resp.Headers["Location"])
		}
		for _, e := range events()[1:] {
			if e.ClickID != 0 {
				t.Errorf("event %+v has a click id", e)
			}
		}

		// the org default reaches an inheriting link through the same lookup
		if err := conversion.SetSettings(ctx, org.ID, conversion.Settings{Enabled: true, WindowDays: 90}); err != nil {
			t.Fatal(err)
		}
		resp = linkPasswordDo(t, linkPasswordReq(plain, "10.1.0.4", nil))
		if loc, _ := neturl.Parse(resp.Headers["Location"]); loc.Query().Get(clickid.Param) == "" {
			t.Errorf("inherit with the default on: %q", resp.Headers["Location"])
		}

		// with UTM passthrough too: the click's utm_* and the click id both reach the target, and the stats
		// event records the id that went out
		both := linkPasswordCreate(t, org.ID, `{"target":"https://shop.example/r?a=1","conversionTracking":"on","utmPassthrough":"on"}`)
		req := linkPasswordReq(both, "10.1.0.5", nil)
		req.RawQueryString = "utm_source=news&utm_medium=email"
		req.QueryStringParameters = map[string]string{"utm_source": "news", "utm_medium": "email"}
		n := len(events())
		resp = linkPasswordDo(t, req)
		loc, err = neturl.Parse(resp.Headers["Location"])
		if err != nil {
			t.Fatal(err)
		}
		q := loc.Query()
		if q.Get("a") != "1" || q.Get("utm_source") != "news" || q.Get("utm_medium") != "email" {
			t.Errorf("utm with conversions: %q", resp.Headers["Location"])
		}
		id, ok = clickid.Parse(q.Get(clickid.Param))
		if ev := events(); !ok || len(ev) != n+1 || ev[n].ClickID != id {
			t.Errorf("utm with conversions: location %q, events %+v", resp.Headers["Location"], ev[n:])
		}
	})
}
