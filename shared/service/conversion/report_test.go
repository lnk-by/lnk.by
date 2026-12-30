package conversion

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/stats"
	testdb "github.com/lnk.by/shared/test/db"
)

func reportQuery(org uuid.UUID, from, to time.Time) stats.SummaryQuery {
	return stats.SummaryQuery{Scope: stats.Scope{OrgID: &org}, From: from, To: to, Loc: time.UTC, HistoryDays: -1}
}

func TestConversionReport(t *testing.T) {
	testdb.WithTables(t, append(tables, "campaign"), func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		camp := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'Winter', $2, 'active')", camp, org)
		newLink(t, org, "a")
		newLink(t, org, "b")
		exec(t, "UPDATE shorturl SET campaign_id = $1 WHERE key = 'a'", camp)
		day := time.Now().UTC().Truncate(24 * time.Hour)
		t0 := day.Add(time.Hour)
		ca1 := addClick(t, "a", t0, "DE", "mobile")
		addClick(t, "a", t0, "DE", "desktop")
		cb := addClick(t, "b", t0, "US", "desktop")
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser)
			VALUES ($1, 'a', $2, true, 'DE', '(direct)', 'other', 'other', 'other')`, t0, org) // a bot: not counted

		at := t0.Add(time.Minute)
		_, err := TrackLead(ctx, org, Lead{ClickID: cid(ca1), CustomerID: "u1"}, SourceServer, at)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{CustomerID: "u1", Amount: amount(1000), Currency: "EUR", InvoiceID: "1"}, SourceServer, at)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{ClickID: cid(cb), Amount: amount(500), Currency: "USD", InvoiceID: "2"}, SourceBrowser, at)
		require.NoError(t, err)
		_, err = TrackRefund(ctx, org, Refund{InvoiceID: "1", Amount: amount(200)}, SourceServer, at)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{Amount: amount(50), Currency: "USD", InvoiceID: "3"}, SourceServer, at) // unattributed
		require.NoError(t, err)

		r, err := stats.ConversionsOf(ctx, reportQuery(org, day, day))
		require.NoError(t, err)
		assert.Equal(t, 3, r.Clicks, "humans only")
		assert.Equal(t, 1, r.Leads)
		assert.Equal(t, 3, r.Sales)
		assert.Equal(t, 1, r.Refunds)
		assert.Equal(t, 1, r.Unverified)
		assert.Equal(t, 1, r.Customers)
		assert.Equal(t, []stats.Revenue{
			{Currency: "EUR", Sales: 1000, Refunds: -200, Net: 800},
			{Currency: "USD", Sales: 550, Refunds: 0, Net: 550},
		}, r.Currencies)
		require.Len(t, r.ByDay, 1)
		assert.Equal(t, 3, r.ByDay[0].Clicks)

		byValue := func(dim string) map[string]stats.ConvRow {
			m := map[string]stats.ConvRow{}
			for _, row := range r.Breakdowns[dim] {
				m[row.Value] = row
			}
			return m
		}
		links := byValue(stats.ConvDimLink)
		assert.Equal(t, 2, links["a"].Clicks)
		assert.Equal(t, 1, links["a"].Leads)
		assert.Equal(t, 1, links["a"].Sales)
		assert.Equal(t, int64(800), links["a"].Revenue["EUR"])
		assert.Equal(t, int64(500), links["b"].Revenue["USD"])
		assert.Equal(t, 1, links[stats.ValueUnattributed].Sales)
		camps := byValue(stats.ConvDimCampaign)
		assert.Equal(t, 2, camps[camp.String()].Clicks)
		assert.Equal(t, 1, camps[stats.ValueNone].Clicks)
		countries := byValue(stats.ConvDimCountry)
		assert.Equal(t, 1, countries["DE"].Sales)
		assert.Equal(t, 2, countries["DE"].Clicks)
		devices := byValue(stats.ConvDimDevice)
		assert.Equal(t, 1, devices["mobile"].Leads)

		// narrowed to link b: its click and its sale; the unattributed sale is not in a link's scope
		q := reportQuery(org, day, day)
		q.Keys = []string{"b"}
		rb, err := stats.ConversionsOf(ctx, q)
		require.NoError(t, err)
		assert.Equal(t, 1, rb.Clicks)
		assert.Equal(t, 1, rb.Sales)
		assert.Equal(t, int64(500), rb.Revenue["USD"])

		// another organization sees nothing of it
		other := newOrg(t, 1)
		ro, err := stats.ConversionsOf(ctx, reportQuery(other, day, day))
		require.NoError(t, err)
		assert.Zero(t, ro.Sales+ro.Clicks+ro.Leads)

		var rows [][]string
		require.NoError(t, stats.ExportConversions(ctx, reportQuery(org, day, day), func(row []string) error {
			rows = append(rows, row)
			return nil
		}))
		require.Len(t, rows, 6) // header + 5
		assert.Equal(t, stats.ConversionCSVHeader, rows[0])
		var refund []string
		for _, row := range rows[1:] {
			if row[1] == "refund" {
				refund = row
			}
		}
		require.NotNil(t, refund)
		assert.Equal(t, "-200", refund[5])
		assert.Equal(t, "EUR", refund[6])
	})
}

// The migration adds everything to a database without it, keeps hand-chosen plan values, and a second run
// changes nothing and doesn't fail (never against a real database: the embedded test Postgres only).
func TestMigration0068(t *testing.T) {
	sql, err := os.ReadFile("../../db/migrations/0068_conversions.sql")
	require.NoError(t, err)
	testdb.WithTables(t, tables, func() {
		exec(t, `DROP TABLE conversion_key, conversion_usage, conversion_customer, conversion_event;
			ALTER TABLE click_event DROP COLUMN click_id;
			ALTER TABLE shorturl DROP COLUMN conversion_tracking;
			ALTER TABLE organization DROP COLUMN conversion_tracking, DROP COLUMN conversion_model, DROP COLUMN conversion_window_days;
			ALTER TABLE entitlement DROP COLUMN conversions_monthly;
			DELETE FROM feature_price WHERE feature = 'conversions_monthly';
			DELETE FROM feature_option WHERE feature = 'conversions_monthly'`)
		org := newOrg(t, 2)
		for range 2 {
			exec(t, string(sql))
		}
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM pg_indexes WHERE indexname = 'idx_click_event_click_id'"))
		assert.Equal(t, 4, scanInt(t, `SELECT count(*) FROM information_schema.tables WHERE table_name IN
			('conversion_event', 'conversion_customer', 'conversion_usage', 'conversion_key')`))
		assert.Equal(t, 25000, scanInt(t, "SELECT conversions_monthly FROM entitlement WHERE id = 'def:org:2'"))
		assert.Equal(t, -1, scanInt(t, "SELECT conversions_monthly FROM entitlement WHERE id = 'def:usr:3'"))
		assert.Equal(t, 0, scanInt(t, "SELECT conversions_monthly FROM entitlement WHERE id = 'root'"))
		assert.Equal(t, 5, scanInt(t, "SELECT count(*) FROM feature_option WHERE feature = 'conversions_monthly'"))
		assert.Equal(t, 90, scanInt(t, "SELECT conversion_window_days FROM organization WHERE id = $1", org))

		// a value chosen by hand stays on a re-run
		exec(t, "UPDATE entitlement SET conversions_monthly = 7 WHERE id = 'def:org:1'")
		exec(t, string(sql))
		assert.Equal(t, 7, scanInt(t, "SELECT conversions_monthly FROM entitlement WHERE id = 'def:org:1'"))
		exec(t, "UPDATE entitlement SET conversions_monthly = 1000 WHERE id = 'def:org:1'")

		// and the schema works after it
		newLink(t, org, "m")
		c := addClick(t, "m", time.Now().UTC().Add(-time.Minute), "US", "desktop")
		res, err := TrackLead(context.Background(), org, Lead{ClickID: cid(c), CustomerID: "z"}, SourceServer, time.Now())
		require.NoError(t, err)
		assert.True(t, res.Attributed)
	})
}
