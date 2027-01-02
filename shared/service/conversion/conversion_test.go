package conversion

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/clickid"
	"github.com/lnk.by/shared/service/stats"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var tables = []string{"organization", "shorturl", "click_event", "conversion_event", "conversion_customer", "conversion_usage", "conversion_key", "entitlement_grant"}

func exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, sql, args...)
	require.NoError(t, err, sql)
}

func scanInt(t *testing.T, sql string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(ctx, sql, args...).Scan(&n), sql)
	return n
}

// newOrg makes an active organization on plan (1 = Starter: 1,000 conversions a month).
func newOrg(t *testing.T, plan int) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	exec(t, "INSERT INTO organization (id, name, status, plan) VALUES ($1, 'Shop', 'active', $2)", id, plan)
	return id
}

func newLink(t *testing.T, org uuid.UUID, key string) {
	t.Helper()
	exec(t, "INSERT INTO shorturl (key, target, organization_id, status) VALUES ($1, 'https://shop.example/', $2, 'active')", key, org)
}

// addClick records a human click on key at ts with a fresh click id, as the redirect + stats.Process would.
func addClick(t *testing.T, key string, ts time.Time, country, device string) int64 {
	t.Helper()
	require.NoError(t, stats.EnsurePartition(context.Background(), ts))
	id := clickid.New(ts)
	exec(t, `INSERT INTO click_event (ts, key, org_id, country, referrer, device, os, browser, click_id)
		VALUES ($1, $2::text, (SELECT organization_id FROM shorturl WHERE key = $2::text), $3, '(direct)', $4, 'other', 'other', $5)`, ts, key, country, device, id)
	return id
}

func cid(id int64) string { return clickid.Format(id) }

func amount(n int64) *int64 { return &n }

var now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func TestSettings(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		s, err := GetSettings(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, Settings{Enabled: false, Model: ModelLast, WindowDays: 90}, s)

		require.NoError(t, SetSettings(ctx, org, Settings{Enabled: true, Model: ModelFirst, WindowDays: 30}))
		s, err = GetSettings(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, Settings{Enabled: true, Model: ModelFirst, WindowDays: 30}, s)

		for _, bad := range []Settings{{Model: "middle", WindowDays: 30}, {WindowDays: 0}, {WindowDays: 366}} {
			assert.ErrorIs(t, SetSettings(ctx, org, bad), service.ErrValidation, "%+v", bad)
		}
		require.NoError(t, SetSettings(ctx, org, Settings{WindowDays: 1})) // an empty model is last click
		s, _ = GetSettings(ctx, org)
		assert.Equal(t, ModelLast, s.Model)
		assert.ErrorIs(t, SetSettings(ctx, uuid.Must(uuid.NewV4()), Settings{WindowDays: 5}), service.ErrNotFound)
		_, err = GetSettings(ctx, uuid.Must(uuid.NewV4()))
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}

// The click id written by stats.Process (the redirect's path, on both server and AWS) is what a lead finds.
func TestClickIDFlowsFromProcessToLead(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		at := time.Now().UTC()
		id := clickid.New(at)
		require.NoError(t, stats.Process(ctx, stats.Event{Key: "abc", UserAgent: "Mozilla/5.0 (Windows NT 10.0) Chrome/120", Timestamp: at, Country: "DE", ClickID: id}))
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM click_event WHERE click_id = $1", id))

		res, err := TrackLead(ctx, org, Lead{ClickID: cid(id), CustomerID: "cust-1"}, SourceServer, at.Add(time.Minute))
		require.NoError(t, err)
		assert.True(t, res.Attributed)
		assert.Equal(t, "abc", res.Key)
		assert.True(t, res.Verified)
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_event WHERE country = 'DE' AND type = 'lead'"))
	})
}

func TestLeadThenSaleWithoutClickID(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		c := addClick(t, "abc", now.Add(-48*time.Hour), "FR", "mobile")

		lead, err := TrackLead(ctx, org, Lead{ClickID: cid(c), CustomerID: "alice@example.com", EventName: "signup"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, lead.Attributed)
		assert.Equal(t, cid(c), lead.ClickID)

		// the customer id is stored only as a hash
		assert.Equal(t, 0, scanInt(t, "SELECT count(*) FROM conversion_event WHERE position('alice' in encode(customer, 'escape')) > 0"))
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_customer WHERE lead_at IS NOT NULL"))

		sale, err := TrackSale(ctx, org, Sale{CustomerID: "alice@example.com", Amount: amount(4999), Currency: "usd", InvoiceID: "inv-1"}, SourceServer, now.Add(time.Hour))
		require.NoError(t, err)
		assert.True(t, sale.Attributed, "credited through the customer's lead")
		assert.Equal(t, "abc", sale.Key)
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_event WHERE type = 'sale' AND currency = 'USD' AND amount = 4999 AND country = 'FR' AND device = 'mobile'"))

		// a sale for an unknown customer without a click is stored, unattributed
		other, err := TrackSale(ctx, org, Sale{CustomerID: "bob", Amount: amount(100), Currency: "EUR", InvoiceID: "inv-2"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, other.Attributed)
		assert.Equal(t, 3, scanInt(t, "SELECT conversions FROM conversion_usage WHERE organization_id = $1", org))
	})
}

func TestAttributionModels(t *testing.T) {
	for _, tc := range []struct {
		model Model
		want  string
	}{{ModelLast, "second"}, {ModelFirst, "first"}} {
		t.Run(string(tc.model), func(t *testing.T) {
			testdb.WithTables(t, tables, func() {
				ctx := context.Background()
				org := newOrg(t, 1)
				require.NoError(t, SetSettings(ctx, org, Settings{Model: tc.model, WindowDays: 90}))
				newLink(t, org, "first")
				newLink(t, org, "second")
				c1 := addClick(t, "first", now.Add(-10*24*time.Hour), "US", "desktop")
				c2 := addClick(t, "second", now.Add(-2*24*time.Hour), "US", "desktop")
				_, err := TrackLead(ctx, org, Lead{ClickID: cid(c1), CustomerID: "carol"}, SourceServer, now.Add(-9*24*time.Hour))
				require.NoError(t, err)
				// the second visit comes with the sale's click id; the customer is attached to it too
				sale, err := TrackSale(ctx, org, Sale{ClickID: cid(c2), CustomerID: "carol", Amount: amount(1000), Currency: "USD", InvoiceID: "i1"}, SourceServer, now)
				require.NoError(t, err)
				assert.Equal(t, tc.want, sale.Key)
				// and a later sale without a click id follows the model too
				later, err := TrackSale(ctx, org, Sale{CustomerID: "carol", Amount: amount(500), Currency: "USD", InvoiceID: "i2"}, SourceServer, now.Add(time.Hour))
				require.NoError(t, err)
				assert.Equal(t, tc.want, later.Key)
			})
		})
	}
}

func TestAttributionWindowEdges(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		require.NoError(t, SetSettings(ctx, org, Settings{Model: ModelLast, WindowDays: 30}))
		newLink(t, org, "abc")
		inside := addClick(t, "abc", now.Add(-30*24*time.Hour+time.Minute), "US", "desktop")
		outside := addClick(t, "abc", now.Add(-30*24*time.Hour-time.Minute), "US", "desktop")

		res, err := TrackLead(ctx, org, Lead{ClickID: cid(inside), CustomerID: "in"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, res.Attributed, "a click just inside the window")

		res, err = TrackLead(ctx, org, Lead{ClickID: cid(outside), CustomerID: "out"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, res.Attributed, "a click just outside the window")
		assert.Equal(t, 0, scanInt(t, "SELECT count(*) FROM conversion_customer c WHERE c.first_click_id = $1", outside), "not attached either")

		// a sale long after the lead: the customer's click has left the window
		res, err = TrackSale(ctx, org, Sale{CustomerID: "in", Amount: amount(1), Currency: "USD", InvoiceID: "late"}, SourceServer, now.Add(24*time.Hour))
		require.NoError(t, err)
		assert.False(t, res.Attributed)

		// a conversion before its click (beyond clock skew) is not credited to it
		future := addClick(t, "abc", now.Add(time.Hour), "US", "desktop")
		res, err = TrackLead(ctx, org, Lead{ClickID: cid(future), CustomerID: "early"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, res.Attributed)
	})
}

func TestSaleWithClickIDOnly(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		c := addClick(t, "abc", now.Add(-time.Hour), "IL", "tablet")
		res, err := TrackSale(ctx, org, Sale{ClickID: cid(c), Amount: amount(2500), Currency: "ILS", InvoiceID: "A-1"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, res.Attributed)
		assert.Equal(t, 0, scanInt(t, "SELECT count(*) FROM conversion_customer"), "no customer, nothing attached")
	})
}

func TestIdempotency(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		c := addClick(t, "abc", now.Add(-time.Hour), "US", "desktop")
		first, err := TrackSale(ctx, org, Sale{ClickID: cid(c), Amount: amount(100), Currency: "USD", InvoiceID: "dup"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, first.Duplicate)
		again, err := TrackSale(ctx, org, Sale{ClickID: cid(c), Amount: amount(999), Currency: "USD", InvoiceID: "dup"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, again.Duplicate)
		assert.Equal(t, first.ID, again.ID)
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_event"))
		assert.Equal(t, 1, scanInt(t, "SELECT conversions FROM conversion_usage"), "a duplicate is not counted")

		// a lead per customer and event name
		_, err = TrackLead(ctx, org, Lead{ClickID: cid(c), CustomerID: "x"}, SourceServer, now)
		require.NoError(t, err)
		dup, err := TrackLead(ctx, org, Lead{ClickID: cid(c), CustomerID: "x"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, dup.Duplicate)
		other, err := TrackLead(ctx, org, Lead{ClickID: cid(c), CustomerID: "x", EventName: "newsletter"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, other.Duplicate)

		// the same invoice id in another organization is another sale
		org2 := newOrg(t, 1)
		res, err := TrackSale(ctx, org2, Sale{Amount: amount(100), Currency: "USD", InvoiceID: "dup"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, res.Duplicate)
	})
}

func TestRefunds(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		c := addClick(t, "abc", now.Add(-time.Hour), "US", "desktop")
		_, err := TrackSale(ctx, org, Sale{ClickID: cid(c), Amount: amount(1000), Currency: "USD", InvoiceID: "inv"}, SourceServer, now)
		require.NoError(t, err)

		part, err := TrackRefund(ctx, org, Refund{InvoiceID: "inv", RefundID: "r1", Amount: amount(300)}, SourceServer, now)
		require.NoError(t, err)
		assert.Equal(t, TypeRefund, part.Type)
		assert.True(t, part.Attributed, "credited to the sale's click")
		assert.Equal(t, "abc", part.Key)

		dup, err := TrackRefund(ctx, org, Refund{InvoiceID: "inv", RefundID: "r1", Amount: amount(300)}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, dup.Duplicate)

		_, err = TrackRefund(ctx, org, Refund{InvoiceID: "inv", RefundID: "r2", Amount: amount(800)}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrValidation, "more than is left")

		rest, err := TrackRefund(ctx, org, Refund{InvoiceID: "inv"}, SourceServer, now) // the rest: 700
		require.NoError(t, err)
		assert.False(t, rest.Duplicate)
		assert.Equal(t, 0, scanInt(t, "SELECT sum(amount)::int FROM conversion_event WHERE org_id = $1", org), "fully refunded")
		assert.Equal(t, -700, scanInt(t, "SELECT amount::int FROM conversion_event WHERE dedupe_key = 'refund:inv:full'"))

		_, err = TrackRefund(ctx, org, Refund{InvoiceID: "inv", RefundID: "r3"}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrValidation, "nothing left")
		_, err = TrackRefund(ctx, org, Refund{InvoiceID: "nope"}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrNotFound)
		_, err = TrackRefund(ctx, org, Refund{InvoiceID: "inv", Amount: amount(-5)}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrValidation)
	})
}

func TestQuotaAndEntitlement(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		free := newOrg(t, 0)
		_, err := TrackSale(ctx, free, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "x"}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrForbidden, "not on the free plan")
		assert.Contains(t, err.Error(), "not available")

		org := newOrg(t, 1) // Starter: 1,000 a month
		exec(t, "INSERT INTO conversion_usage (organization_id, month, conversions) VALUES ($1, $2, 999)", org, Month(now))
		_, err = TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "last"}, SourceServer, now)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "over"}, SourceServer, now)
		assert.ErrorIs(t, err, service.ErrForbidden)
		assert.Contains(t, err.Error(), "quota of 1000")
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_event WHERE org_id = $1", org), "the refused sale was not stored")
		// a replay of an accepted sale is still answered (as a duplicate) at the limit
		dup, err := TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "last"}, SourceServer, now)
		require.NoError(t, err)
		assert.True(t, dup.Duplicate)
		// next month starts again
		_, err = TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "next"}, SourceServer, now.AddDate(0, 1, 0))
		require.NoError(t, err)
		used, err := Used(ctx, org, now)
		require.NoError(t, err)
		assert.Equal(t, 1000, used)

		unlimited := newOrg(t, 3)
		exec(t, "INSERT INTO conversion_usage (organization_id, month, conversions) VALUES ($1, $2, 5000000)", unlimited, Month(now))
		_, err = TrackSale(ctx, unlimited, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "u"}, SourceServer, now)
		require.NoError(t, err)
	})
}

func TestUnknownClickAndBrowserSource(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "abc")
		other := newOrg(t, 1)
		newLink(t, other, "theirs")
		theirs := addClick(t, "theirs", now.Add(-time.Hour), "US", "desktop")

		_, err := TrackLead(ctx, org, Lead{ClickID: cid(theirs), CustomerID: "a"}, SourceServer, now)
		assert.ErrorIs(t, err, ErrUnknownClick, "another organization's click is unknown here")
		assert.True(t, errors.Is(err, service.ErrNotFound))

		res, err := TrackLead(ctx, org, Lead{ClickID: cid(theirs), CustomerID: "a"}, SourceBrowser, now)
		require.NoError(t, err, "a browser call is not refused for a stale cookie")
		assert.False(t, res.Attributed)
		assert.False(t, res.Verified)

		mine := addClick(t, "abc", now.Add(-time.Hour), "US", "desktop")
		res, err = TrackLead(ctx, org, Lead{ClickID: cid(mine)}, SourceBrowser, now)
		require.NoError(t, err, "a browser lead may come without a customer id")
		assert.True(t, res.Attributed)
		assert.Equal(t, 2, scanInt(t, "SELECT count(*) FROM conversion_event WHERE NOT verified AND source = 'browser'"))
	})
}

func TestValidation(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		future := now.Add(time.Hour)
		old := now.AddDate(-2, 0, 0)
		for name, err := range map[string]error{
			"lead without anything":  second(TrackLead(ctx, org, Lead{}, SourceServer, now)),
			"bad click id":           second(TrackLead(ctx, org, Lead{ClickID: "not-an-id!", CustomerID: "a"}, SourceServer, now)),
			"long event name":        second(TrackLead(ctx, org, Lead{CustomerID: "a", EventName: strings.Repeat("x", 65)}, SourceServer, now)),
			"long customer id":       second(TrackLead(ctx, org, Lead{CustomerID: strings.Repeat("x", 257)}, SourceServer, now)),
			"future timestamp":       second(TrackLead(ctx, org, Lead{CustomerID: "a", Timestamp: &future}, SourceServer, now)),
			"old timestamp":          second(TrackLead(ctx, org, Lead{CustomerID: "a", Timestamp: &old}, SourceServer, now)),
			"no amount":              second(TrackSale(ctx, org, Sale{Currency: "USD", InvoiceID: "i"}, SourceServer, now)),
			"negative amount":        second(TrackSale(ctx, org, Sale{Amount: amount(-1), Currency: "USD", InvoiceID: "i"}, SourceServer, now)),
			"huge amount":            second(TrackSale(ctx, org, Sale{Amount: amount(MaxAmount + 1), Currency: "USD", InvoiceID: "i"}, SourceServer, now)),
			"bad currency":           second(TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "US", InvoiceID: "i"}, SourceServer, now)),
			"no invoice":             second(TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD"}, SourceServer, now)),
			"invoice with spaces":    second(TrackSale(ctx, org, Sale{Amount: amount(1), Currency: "USD", InvoiceID: "a b"}, SourceServer, now)),
			"refund without invoice": second(TrackRefund(ctx, org, Refund{}, SourceServer, now)),
		} {
			assert.ErrorIs(t, err, service.ErrValidation, name)
		}
		assert.Equal(t, 0, scanInt(t, "SELECT count(*) FROM conversion_event"))
	})
}

func second[T any](_ T, err error) error { return err }

// A link deleted after its click: the sale is kept, unattributed.
func TestDeletedLinkKeepsRevenue(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		newLink(t, org, "gone")
		c := addClick(t, "gone", now.Add(-time.Hour), "US", "desktop")
		_, err := TrackLead(ctx, org, Lead{ClickID: cid(c), CustomerID: "d"}, SourceServer, now)
		require.NoError(t, err)
		exec(t, "DELETE FROM shorturl WHERE key = 'gone'")
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_event WHERE key IS NULL"), "the lead lost its link")
		res, err := TrackSale(ctx, org, Sale{CustomerID: "d", Amount: amount(10), Currency: "USD", InvoiceID: "g"}, SourceServer, now)
		require.NoError(t, err)
		assert.False(t, res.Attributed)
	})
}
