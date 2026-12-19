package stats

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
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

// dimCounts returns value -> clicks for one dim of a key on a day.
func dimCounts(t *testing.T, key, day, dim string) map[string]int {
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	rows, err := conn.Query(context.Background(),
		"SELECT value, clicks FROM click_dim_daily WHERE key = $1 AND day = $2::date AND dim = $3", key, day, dim)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var v string
		var n int
		require.NoError(t, rows.Scan(&v, &n))
		out[v] = n
	}
	return out
}

func seedCounters(t *testing.T, key string) {
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	for _, tbl := range []string{"total_count", "useragent_count", "country_count"} {
		_, err := conn.Exec(context.Background(), "INSERT INTO "+tbl+" (key) VALUES ($1)", key)
		require.NoError(t, err)
	}
}

func TestProcessRecordsDims(t *testing.T) {
	tables := append([]string{"qr_code", "shorturl"}, countTables...)
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		const key = "dims1"
		seedCounters(t, key)
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "INSERT INTO shorturl (key, target) VALUES ($1, 'https://example.com')", key)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "INSERT INTO qr_code (id, key, ref) VALUES (gen_random_uuid(), $1, 'flyer')", key)
		require.NoError(t, err)
		conn.Release()

		now := time.Now().UTC()
		day := now.Format(time.DateOnly)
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

		// every click still counts for limits
		assert.Equal(t, 5, testdb.ScanInt(t, "SELECT total FROM total_count WHERE key = $1", key))
		// the bot went to bot_hourly_count only
		assert.Equal(t, 1, testdb.ScanInt(t, fmt.Sprintf("SELECT hour%02d FROM bot_hourly_count WHERE key = $1", now.Hour()), key))
		assert.Equal(t, map[string]int{"x.com": 2, ValueDirect: 2}, dimCounts(t, key, day, DimReferrer))
		assert.Equal(t, map[string]int{"link": 2, "qr": 2}, dimCounts(t, key, day, DimSource))
		assert.Equal(t, map[string]int{"flyer": 1, ValueUnknown: 1}, dimCounts(t, key, day, DimQR))
		assert.Equal(t, map[string]int{"newsletter": 1}, dimCounts(t, key, day, DimRef))
		// QR vs link, the code ref and the tags are also kept per UTC hour; other dims are not
		hour := now.Truncate(time.Hour).Format("2006-01-02 15:04:05")
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT clicks FROM click_dim_hourly WHERE key = $1 AND at = $2::timestamp AND dim = 'source' AND value = 'qr'", key, hour))
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT clicks FROM click_dim_hourly WHERE key = $1 AND at = $2::timestamp AND dim = 'source' AND value = 'link'", key, hour))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT clicks FROM click_dim_hourly WHERE key = $1 AND at = $2::timestamp AND dim = 'qr' AND value = $3", key, hour, ValueUnknown))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT clicks FROM click_dim_hourly WHERE key = $1 AND at = $2::timestamp AND dim = 'ref' AND value = 'newsletter'", key, hour))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT clicks FROM click_dim_hourly WHERE key = $1 AND at = $2::timestamp AND dim = 'utm_source' AND value = 'mail'", key, hour))
		assert.Equal(t, 8, testdb.ScanInt(t, "SELECT sum(clicks)::int FROM click_dim_hourly WHERE key = $1", key)) // 4 source + 2 qr + ref + utm_source
		assert.Equal(t, map[string]int{"mail": 1}, dimCounts(t, key, day, DimUTMSource))
		assert.Equal(t, map[string]int{"UNKNOWN": 3, "DE": 1}, dimCounts(t, key, day, DimCountry))
		assert.Equal(t, map[string]int{"desktop": 4}, dimCounts(t, key, day, DimDevice))
		assert.Equal(t, map[string]int{"windows": 4}, dimCounts(t, key, day, DimOS))
		assert.Equal(t, map[string]int{"chrome": 4}, dimCounts(t, key, day, DimBrowser))
	})
}

func TestProcessCapsDistinctValues(t *testing.T) {
	testdb.WithTables(t, countTables, func() {
		ctx := context.Background()
		const key = "cap1"
		seedCounters(t, key)
		now := time.Now().UTC()
		for i := 0; i < maxDistinctPerDay+5; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, Timestamp: now, UserAgent: chromeUA, Ref: fmt.Sprintf("r%d", i)}))
		}
		refs := dimCounts(t, key, now.Format(time.DateOnly), DimRef)
		assert.Len(t, refs, maxDistinctPerDay+1) // the cap, plus (other)
		assert.Equal(t, 5, refs[ValueOther])
		// the hourly rows fold the same way, so visitor-made tags cannot grow them without bound
		assert.Equal(t, maxDistinctPerDay+1, testdb.ScanInt(t, "SELECT count(*)::int FROM click_dim_hourly WHERE key = $1 AND dim = 'ref'", key))
		assert.Equal(t, 5, testdb.ScanInt(t, "SELECT sum(clicks)::int FROM click_dim_hourly WHERE key = $1 AND dim = 'ref' AND value = $2", key, ValueOther))
		// an existing value keeps counting past the cap
		require.NoError(t, Process(ctx, Event{Key: key, Timestamp: now, UserAgent: chromeUA, Ref: "r0"}))
		assert.Equal(t, 2, dimCounts(t, key, now.Format(time.DateOnly), DimRef)["r0"])
	})
}
