package stats

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var countTables = []string{"total_count", "daily_count", "hourly_count", "useragent_count", "country_count", "click_dim_daily", "click_dim_hourly", "bot_hourly_count"}

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := db.Start(context.Background())
			defer stop()

			return m.Run()
		}(),
	)
}

// ---- pure logic ----

func TestEventValidate(t *testing.T) {
	assert.Error(t, (&Event{}).Validate())
	assert.NoError(t, (&Event{Key: "k"}).Validate())
}

func TestB2I(t *testing.T) {
	assert.Equal(t, 1, b2i(true))
	assert.Equal(t, 0, b2i(false))
}

func TestGeoReceiver(t *testing.T) {
	// The receiver is a pure SQL builder over the country already resolved onto the event.
	assert.Contains(t, geoReceiver(context.Background(), Event{Country: "US"}), "C_US = C_US + 1")
	assert.Contains(t, geoReceiver(context.Background(), Event{}), "C_UNKNOWN = C_UNKNOWN + 1")
}

func TestResolveCountryEdgeHeader(t *testing.T) {
	// An edge-provided country short-circuits ahead of IP geo / org hint, normalized to upper-case,
	// so this path needs neither MaxMind nor the DB.
	assert.Equal(t, "GB", ResolveCountry(context.Background(), " gb ", "1.2.3.4", nil))
	assert.Equal(t, "US", ResolveCountry(context.Background(), "us", "", nil))
}

func TestResolveCountryFallsThroughToEmpty(t *testing.T) {
	// No edge header, MaxMind is uninitialized in unit tests (IPToCountry returns ""), and no org, so
	// the chain exhausts to "" — which the receiver records as UNKNOWN. A blank/whitespace edge header
	// must not count as a resolved country.
	assert.Equal(t, "", ResolveCountry(context.Background(), "", "8.8.8.8", nil))
	assert.Equal(t, "", ResolveCountry(context.Background(), "   ", "8.8.8.8", nil))
}

func TestUpdateUserAgentBasedStatistics(t *testing.T) {
	chrome := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	sql := updateUserAgentBasedStatistics(context.Background(), Event{UserAgent: chrome})
	assert.Contains(t, sql, "browser_chrome = browser_chrome + 1")
	assert.Contains(t, sql, "device_desktop = device_desktop + 1")
	assert.Contains(t, sql, "os_windows = os_windows + 1")
}

// ---- DB-backed ----

func TestProcess(t *testing.T) {
	db.WithTables(t, countTables, func() {
		const key = "statskey"

		// Only the one-row-per-key counters are seeded; daily/hourly rows are created lazily
		// by Process's upserts.
		e := &Event{Key: key}
		for _, sql := range []service.CreateSQL[*Event]{CreateTotalSQL, CreateUserAgentSQL, CreateCountrySQL} {
			_, err := service.CreateRecord(context.Background(), sql, e, 0)
			require.NoError(t, err)
		}

		now := time.Now().UTC()
		err := Process(context.Background(), Event{
			Key:       key,
			IP:        "8.8.8.8", // no maxmind db loaded in tests -> counted as UNKNOWN
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0 Safari/537.36",
			Timestamp: now,
		})
		require.NoError(t, err)

		assert.Equal(t, 1, db.ScanInt(t, "SELECT total FROM total_count WHERE key=$1", key))
		assert.Equal(t, 1, db.ScanInt(t,
			fmt.Sprintf("SELECT d%02d FROM daily_count WHERE key=$1 AND yr=%d AND mon=%d", now.Day(), now.Year(), int(now.Month())), key))
		assert.Equal(t, 1, db.ScanInt(t,
			fmt.Sprintf("SELECT hour%02d FROM hourly_count WHERE key=$1 AND bucket_date='%s'", now.Hour(), now.Format("2006-01-02")), key))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT c_unknown FROM country_count WHERE key=$1", key))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT browser_chrome FROM useragent_count WHERE key=$1", key))
	})
}

// TestProcessUpsertBranches validates both arms of the UPDATE-first CTE directly on the
// counter columns: the period's first click INSERTs (count -> 1), the next UPDATEs the same
// row (-> 2, no duplicate), and a click in a new period INSERTs a fresh row.
func TestProcessUpsertBranches(t *testing.T) {
	db.WithTables(t, countTables, func() {
		ctx := context.Background()
		const key = "upsertkey"

		e := &Event{Key: key}
		for _, sql := range []service.CreateSQL[*Event]{CreateTotalSQL, CreateUserAgentSQL, CreateCountrySQL} {
			_, err := service.CreateRecord(ctx, sql, e, 0)
			require.NoError(t, err)
		}

		// fixed timestamp -> d15, hour14, mon=3, yr=2026 (avoids hour/day boundary flakiness)
		ts := time.Date(2026, 3, 15, 14, 30, 0, 0, time.UTC)
		ev := Event{Key: key, IP: "1.2.3.4", UserAgent: "Mozilla/5.0", Timestamp: ts}

		dailyQ := "SELECT d15 FROM daily_count WHERE key=$1 AND yr=2026 AND mon=3"
		hourlyQ := "SELECT hour14 FROM hourly_count WHERE key=$1 AND bucket_date='2026-03-15'"

		// first click -> INSERT branch -> 1
		require.NoError(t, Process(ctx, ev))
		assert.Equal(t, 1, db.ScanInt(t, dailyQ, key), "first click inserts the period row at 1")
		assert.Equal(t, 1, db.ScanInt(t, hourlyQ, key))

		// second click, same period -> UPDATE branch -> 2, and no duplicate row
		require.NoError(t, Process(ctx, ev))
		assert.Equal(t, 2, db.ScanInt(t, dailyQ, key), "second click updates the existing row to 2")
		assert.Equal(t, 2, db.ScanInt(t, hourlyQ, key))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM daily_count WHERE key=$1", key), "no duplicate daily row")
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM hourly_count WHERE key=$1", key), "no duplicate hourly row")

		// a click in a NEW period -> INSERT branch again (new hourly row; new day-of-month column)
		next := Event{Key: key, UserAgent: "Mozilla/5.0", Timestamp: ts.AddDate(0, 0, 1)} // 2026-03-16
		require.NoError(t, Process(ctx, next))
		assert.Equal(t, 2, db.ScanInt(t, "SELECT count(*) FROM hourly_count WHERE key=$1", key), "new day -> new hourly row")
		assert.Equal(t, 1, db.ScanInt(t, "SELECT hour14 FROM hourly_count WHERE key=$1 AND bucket_date='2026-03-16'", key))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT d16 FROM daily_count WHERE key=$1 AND yr=2026 AND mon=3", key), "same month row, new day column")
		assert.Equal(t, 2, db.ScanInt(t, dailyQ, key), "d15 unchanged by the next-day click")
	})
}

// TestProcessPublishesNotifications: a click of a subscribed organization's link writes its
// notification events in the counters' batch; nothing is written for others, and bots are no clicks.
func TestProcessPublishesNotifications(t *testing.T) {
	db.WithTables(t, countTables, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		const key = "notifykey"
		e := &Event{Key: key}
		for _, sql := range []service.CreateSQL[*Event]{CreateTotalSQL, CreateUserAgentSQL, CreateCountrySQL} {
			_, err := service.CreateRecord(ctx, sql, e, 0)
			require.NoError(t, err)
		}
		human := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
		qr := "flyer"
		click := Event{Key: key, UserAgent: human, Timestamp: time.Now().UTC(), OrgID: &org, Country: "DE", QR: &qr, ShortURL: "https://lnk.by/" + key, Target: "https://example.com"}

		// nobody subscribed: counted, nothing published
		require.NoError(t, Process(ctx, click))
		pending, err := notify.Pending(ctx, org)
		require.NoError(t, err)
		assert.Empty(t, pending)

		_, err = notify.CreateSubscription(ctx, org, nil, notify.SubscriptionInput{Name: "clicks", EventTypes: []string{notify.TypeLinkClicked, notify.TypeLinkLimitReached},
			Preset: notify.PresetGeneric, Target: notify.Target{URL: "https://example.com/hook"}})
		require.NoError(t, err)
		require.NoError(t, Process(ctx, click))
		bot := click
		bot.UserAgent = "Googlebot/2.1 (+http://www.google.com/bot.html)"
		require.NoError(t, Process(ctx, bot))
		last := click
		last.LimitsReached = []string{LimitDay}
		require.NoError(t, Process(ctx, last))
		require.NoError(t, Process(ctx, last)) // the same limit again while still pending: deduped

		pending, err = notify.Pending(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{notify.TypeLinkClicked: 3, notify.TypeLinkLimitReached: 1}, pending)
		assert.Equal(t, 5, db.ScanInt(t, "SELECT total FROM total_count WHERE key=$1", key), "every click counted")
		require.NoError(t, notify.DeleteOrg(ctx, org))
	})
}
