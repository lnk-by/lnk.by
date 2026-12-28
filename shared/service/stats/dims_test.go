package stats

import (
	"context"
	"fmt"
	"testing"
	"time"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeReferrer(t *testing.T) {
	for _, tc := range []struct{ raw, own, want string }{
		{"", "", ValueDirect},
		{"   ", "", ValueDirect},
		{"https://www.Example.com:8443/a/b?c=d", "", "example.com"},
		{"https://m.facebook.com/", "", "facebook.com"},
		{"https://l.facebook.com/l.php?u=x", "", "facebook.com"},
		{"https://t.co/abc", "", "x.com"},
		{"https://twitter.com/someone", "", "x.com"},
		{"https://lnkd.in/xyz", "", "linkedin.com"},
		{"https://www.google.de/", "", "google.com"},
		{"https://www.google.co.uk/search?q=x", "", "google.com"},
		{"https://google.com.br/", "", "google.com"},
		{"https://news.google.com/", "", "news.google.com"},
		{"android-app://com.google.android.gm/", "", "mail.google.com"},
		{"https://m.co/", "", "m.co"}, // "m." stripped only from a sub-domain
		{"https://lnk.by/abc", "lnk.by:443", ValueDirect},
		{"not a url", "", ValueOther},
	} {
		assert.Equal(t, tc.want, NormalizeReferrer(tc.raw, tc.own), tc.raw)
	}
}

func TestSanitize(t *testing.T) {
	assert.Equal(t, "spring-sale", Sanitize("  Spring Sale "))
	assert.Equal(t, "a-b--c", Sanitize("a'b;\"c"))
	assert.Equal(t, "", Sanitize(" "))
	long := Sanitize(fmt.Sprintf("%0100d", 0))
	assert.Len(t, long, maxValueLen)
}

func TestSetQuery(t *testing.T) {
	var e Event
	e.SetQuery(map[string]string{"via": "newsletter", "utm_source": "mail"})
	assert.Nil(t, e.QR)
	assert.Equal(t, "newsletter", e.Ref)
	assert.Equal(t, "mail", e.UTMSource)

	e = Event{}
	e.SetQuery(map[string]string{"qr": "", "ref": "a", "via": "b"})
	require.NotNil(t, e.QR)
	assert.Equal(t, "", *e.QR)
	assert.Equal(t, "a", e.Ref) // ref wins over via
}

const (
	chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	botUA    = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

func TestClickOf(t *testing.T) {
	qr := " Flyer "
	c := ClickOf(Event{Key: "k", UserAgent: chromeUA, Referer: "https://t.co/x", Country: " de ", QR: &qr,
		Ref: "News Letter", UTMSource: "Mail", Timestamp: time.Date(2026, 3, 15, 14, 30, 0, 0, time.FixedZone("x", 3600))})
	assert.Equal(t, time.Date(2026, 3, 15, 13, 30, 0, 0, time.UTC), c.TS)
	assert.False(t, c.Bot)
	assert.Equal(t, "DE", c.Country)
	assert.Equal(t, "x.com", c.Referrer)
	assert.Equal(t, []string{"desktop", "windows", "chrome"}, []string{c.Device, c.OS, c.Browser})
	require.NotNil(t, c.QR)
	assert.Equal(t, "flyer", *c.QR)
	assert.Equal(t, "news-letter", c.Ref)
	assert.Equal(t, "mail", c.UTMSource)

	c = ClickOf(Event{Key: "k", UserAgent: botUA})
	assert.True(t, c.Bot)
	assert.Equal(t, CountryUnknown, c.Country)
	assert.Equal(t, ValueDirect, c.Referrer)
	assert.Nil(t, c.QR)
}

// dimCounts returns value -> human clicks for one dimension of a key, from the summary.
func dimCounts(t *testing.T, key, dim string) map[string]int {
	s, err := Summarize(context.Background(), SummaryQuery{Scope: Scope{Keys: []string{key}},
		From: time.Now().UTC().AddDate(0, 0, -1), To: time.Now().UTC(), Loc: time.UTC, HistoryDays: -1}, 3)
	require.NoError(t, err)
	return s.Dims[dim]
}

func TestProcessRecordsDims(t *testing.T) {
	testdb.WithTables(t, []string{"qr_code", "shorturl", "click_event"}, func() {
		ctx := context.Background()
		const key = "dims1"
		exec(t, "INSERT INTO shorturl (key, target) VALUES ($1, 'https://example.com')", key)
		exec(t, "INSERT INTO qr_code (id, key, ref) VALUES (gen_random_uuid(), $1, 'flyer')", key)

		now := time.Now().UTC()
		flyer, stranger := "flyer", "poster"
		clicks := []Event{
			{Referer: "https://t.co/x", Ref: "Newsletter", UTMSource: "mail"},
			{Referer: "https://twitter.com/y", Country: "de"},
			{QR: &flyer},
			{QR: &stranger},
			{UserAgent: botUA, Referer: "https://bots.example/"},
		}
		for _, e := range clicks {
			e.Key, e.Timestamp = key, now
			if e.UserAgent == "" {
				e.UserAgent = chromeUA
			}
			require.NoError(t, Process(ctx, e))
		}

		// one row per click, bots included (they count for limits), no IP kept
		assert.Equal(t, 5, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1", key))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND bot", key))
		// an unregistered QR ref is stored as (unknown)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = $1 AND qr = $2", key, ValueUnknown))

		// the breakdowns count humans only
		assert.Equal(t, map[string]int{"x.com": 2, ValueDirect: 2}, dimCounts(t, key, DimReferrer))
		assert.Equal(t, map[string]int{"link": 2, "qr": 2}, dimCounts(t, key, DimSource))
		assert.Equal(t, map[string]int{"flyer": 1, ValueUnknown: 1}, dimCounts(t, key, DimQR))
		assert.Equal(t, map[string]int{"newsletter": 1}, dimCounts(t, key, DimRef))
		assert.Equal(t, map[string]int{"mail": 1}, dimCounts(t, key, DimUTMSource))
		assert.Equal(t, map[string]int{"UNKNOWN": 3, "DE": 1}, dimCounts(t, key, DimCountry))
		assert.Equal(t, map[string]int{"desktop": 4}, dimCounts(t, key, DimDevice))
		assert.Equal(t, map[string]int{"windows": 4}, dimCounts(t, key, DimOS))
		assert.Equal(t, map[string]int{"chrome": 4}, dimCounts(t, key, DimBrowser))
	})
}

func TestBreakdownFoldsLongTail(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "click_event"}, func() {
		ctx := context.Background()
		const key = "cap1"
		exec(t, "INSERT INTO shorturl (key, target) VALUES ($1, 'https://example.com')", key)
		now := time.Now().UTC()
		for i := 0; i < maxDimValues+5; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, Timestamp: now, UserAgent: chromeUA, Ref: fmt.Sprintf("r%03d", i)}))
		}
		require.NoError(t, Process(ctx, Event{Key: key, Timestamp: now, UserAgent: chromeUA, Ref: "r000"}))
		refs := dimCounts(t, key, DimRef)
		assert.Len(t, refs, maxDimValues+1) // the top values, plus (other)
		assert.Equal(t, 2, refs["r000"])
		assert.Equal(t, 5, refs[ValueOther]) // r100..r104
	})
}
