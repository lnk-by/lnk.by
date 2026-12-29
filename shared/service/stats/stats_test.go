package stats

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var clickTables = []string{"click_event"}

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

func TestResolveCountryEdgeHeader(t *testing.T) {
	// An edge-provided country short-circuits ahead of IP geo / org hint, normalized to upper-case,
	// so this path needs neither MaxMind nor the DB.
	assert.Equal(t, "GB", ResolveCountry(context.Background(), " gb ", "1.2.3.4", nil))
	assert.Equal(t, "US", ResolveCountry(context.Background(), "us", "", nil))
}

func TestResolveCountryFallsThroughToEmpty(t *testing.T) {
	// No edge header, MaxMind is uninitialized in unit tests (IPToCountry returns ""), and no org, so
	// the chain exhausts to "" — which is stored as UNKNOWN. A blank/whitespace edge header
	// must not count as a resolved country.
	assert.Equal(t, "", ResolveCountry(context.Background(), "", "8.8.8.8", nil))
	assert.Equal(t, "", ResolveCountry(context.Background(), "   ", "8.8.8.8", nil))
}

// ---- DB-backed ----

func TestProcess(t *testing.T) {
	db.WithTables(t, []string{"shorturl", "organization", "click_event"}, func() {
		ctx := context.Background()
		const key = "statskey"
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ($1, 'https://example.com', $2)", key, org)

		now := time.Now().UTC()
		require.NoError(t, Process(ctx, Event{
			Key:       key,
			IP:        "8.8.8.8", // no maxmind db loaded in tests -> UNKNOWN
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0 Safari/537.36",
			Timestamp: now,
		}))

		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key=$1", key))
		// the organization comes from the link
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key=$1 AND org_id=$2", key, org))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key=$1 AND country='UNKNOWN' AND browser='chrome' AND qr IS NULL AND ref IS NULL", key))
	})
}

// TestProcessCreatesMissingPartition: a click in a month without a partition creates it and is recorded.
func TestProcessCreatesMissingPartition(t *testing.T) {
	db.WithTables(t, clickTables, func() {
		ctx := context.Background()
		ts := time.Date(2031, 7, 4, 10, 0, 0, 0, time.UTC)
		require.NoError(t, Process(ctx, Event{Key: "future", UserAgent: "Mozilla/5.0", Timestamp: ts}))
		require.NoError(t, Process(ctx, Event{Key: "future", UserAgent: "Mozilla/5.0", Timestamp: ts}))
		assert.Equal(t, 2, db.ScanInt(t, "SELECT count(*) FROM click_event_y2031m07"))
		// the month's exit_event partition (docs/FLOWS.md) comes with it
		assert.Equal(t, 0, db.ScanInt(t, "SELECT count(*) FROM exit_event_y2031m07"))
		exec(t, "DROP TABLE click_event_y2031m07, exit_event_y2031m07")
	})
}

// TestLinkTriggers: deleting a link deletes its clicks; moving it to another organization moves them.
func TestLinkTriggers(t *testing.T) {
	db.WithTables(t, []string{"shorturl", "organization", "click_event"}, func() {
		ctx := context.Background()
		a, b := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A'), ($2, 'B')", a, b)
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('t1', 'https://e.com', $1), ('t2', 'https://e.com', $1)", a)
		for _, k := range []string{"t1", "t1", "t2"} {
			require.NoError(t, Process(ctx, Event{Key: k, UserAgent: "Mozilla/5.0"}))
		}
		exec(t, "UPDATE shorturl SET organization_id = $1 WHERE key = 't1'", b)
		assert.Equal(t, 2, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE org_id = $1", b))
		exec(t, "DELETE FROM shorturl WHERE key = 't1'")
		assert.Equal(t, 0, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 't1'"))
		assert.Equal(t, 1, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 't2'"))
	})
}

// TestProcessPublishesNotifications: a click of a subscribed organization's link writes its
// notification events in the click's batch; nothing is written for others, and bots are no clicks.
func TestProcessPublishesNotifications(t *testing.T) {
	db.WithTables(t, clickTables, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		const key = "notifykey"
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
		botAtLimit := bot // a bot on a link with one click left doesn't use it up: no limit_reached
		botAtLimit.LimitsReached = []string{LimitTotal}
		require.NoError(t, Process(ctx, botAtLimit))
		last := click
		last.LimitsReached = []string{LimitDay}
		require.NoError(t, Process(ctx, last))
		require.NoError(t, Process(ctx, last)) // the same limit again while still pending: deduped

		pending, err = notify.Pending(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{notify.TypeLinkClicked: 3, notify.TypeLinkLimitReached: 1}, pending)
		assert.Equal(t, 6, db.ScanInt(t, "SELECT count(*) FROM click_event WHERE key=$1", key), "every click recorded")
		require.NoError(t, notify.DeleteOrg(ctx, org))
	})
}
