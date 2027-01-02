package conversion

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/stats"
	testdb "github.com/lnk.by/shared/test/db"
)

// Breakdown rows are ranked by sales, then leads, then clicks, then value, and each breakdown is cut at 100
// rows (the busiest kept).
func TestConversionReportRankingAndCap(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		day := time.Now().UTC().Truncate(24 * time.Hour)
		t0 := day.Add(time.Hour)
		require.NoError(t, stats.EnsurePartition(ctx, t0))

		// 105 links with one human click each ("l000".."l104"): the cap drops five of them.
		exec(t, `INSERT INTO shorturl (key, target, organization_id, status)
			SELECT 'l' || lpad(i::text, 3, '0'), 'https://shop.example/', $1, 'active' FROM generate_series(0, 104) i`, org)
		exec(t, `INSERT INTO click_event (ts, key, org_id, country, referrer, device, os, browser)
			SELECT $1, 'l' || lpad(i::text, 3, '0'), $2, 'DE', '(direct)', 'desktop', 'other', 'other' FROM generate_series(0, 104) i`, t0, org)
		// the ranking: l104 has a sale; l103 a lead; l102 two more clicks; the rest tie and go by key
		sale := addClick(t, "l104", t0, "DE", "desktop")
		lead := addClick(t, "l103", t0, "DE", "desktop")
		addClick(t, "l102", t0, "DE", "desktop")
		addClick(t, "l102", t0, "DE", "desktop")
		at := t0.Add(time.Minute)
		_, err := TrackSale(ctx, org, Sale{ClickID: cid(sale), Amount: amount(100), Currency: "USD", InvoiceID: "s1"}, SourceServer, at)
		require.NoError(t, err)
		_, err = TrackLead(ctx, org, Lead{ClickID: cid(lead), CustomerID: "c1"}, SourceServer, at)
		require.NoError(t, err)

		q := reportQuery(org, day, day)
		q.Filters = map[string][]string{"country": {"US"}} // drill-down filters don't narrow conversions
		r, err := stats.ConversionsOf(ctx, q)
		require.NoError(t, err)
		assert.Equal(t, 105+4, r.Clicks, "filters ignored")
		links := r.Breakdowns[stats.ConvDimLink]
		require.Len(t, links, 100)
		assert.Equal(t, []string{"l104", "l103", "l102", "l000", "l001"}, []string{links[0].Value, links[1].Value, links[2].Value, links[3].Value, links[4].Value})
		assert.Equal(t, "l096", links[99].Value, "the quietest (by key) are cut")
		assert.Equal(t, 1, len(r.Breakdowns[stats.ConvDimCountry]))
	})
}

// The export narrows to the links (or campaign) in scope, defuses values a spreadsheet would run, and stops at
// the first error of its consumer.
func TestExportScopeAndFormulas(t *testing.T) {
	testdb.WithTables(t, append(tables, "campaign"), func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		camp := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'Spring', $2, 'active')", camp, org)
		newLink(t, org, "a")
		newLink(t, org, "b")
		exec(t, "UPDATE shorturl SET campaign_id = $1 WHERE key = 'a'", camp)
		day := time.Now().UTC().Truncate(24 * time.Hour)
		t0 := day.Add(time.Hour)
		ca := addClick(t, "a", t0, "DE", "mobile")
		cb := addClick(t, "b", t0, "US", "desktop")
		at := t0.Add(time.Minute)
		_, err := TrackLead(ctx, org, Lead{ClickID: cid(ca), CustomerID: "secret@example.com", EventName: "=HYPERLINK(\"http://x\")"}, SourceServer, at)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{ClickID: cid(cb), Amount: amount(700), Currency: "EUR", InvoiceID: "+1-INV"}, SourceBrowser, at)
		require.NoError(t, err)
		_, err = TrackSale(ctx, org, Sale{Amount: amount(5), Currency: "USD", InvoiceID: "@none"}, SourceServer, at) // unattributed
		require.NoError(t, err)

		export := func(q stats.SummaryQuery) [][]string {
			t.Helper()
			var rows [][]string
			require.NoError(t, stats.ExportConversions(ctx, q, func(row []string) error {
				rows = append(rows, row)
				return nil
			}))
			return rows
		}

		all := export(reportQuery(org, day, day))
		require.Len(t, all, 4)
		byKey := map[string][]string{}
		for _, row := range all[1:] {
			byKey[row[3]] = row
			for _, cell := range row {
				assert.NotContains(t, cell, "secret@example.com", "the customer is never exported")
			}
		}
		assert.Equal(t, `'=HYPERLINK("http://x")`, byKey["a"][2], "a formula event name is defused")
		assert.Equal(t, camp.String(), byKey["a"][4])
		assert.Equal(t, "mobile", byKey["a"][11])
		assert.NotEmpty(t, byKey["a"][13], "the click time")
		assert.Equal(t, "'+1-INV", byKey["b"][7])
		assert.Equal(t, []string{"browser", "false"}, byKey["b"][8:10])
		assert.Equal(t, "'@none", byKey[""][7])
		assert.Empty(t, byKey[""][13], "no click")

		q := reportQuery(org, day, day)
		q.Keys = []string{"b"}
		rows := export(q)
		require.Len(t, rows, 2, "one link: its sale only, not the unattributed one")
		assert.Equal(t, "b", rows[1][3])

		q = reportQuery(org, day, day)
		q.CampaignID = &camp
		rows = export(q)
		require.Len(t, rows, 2)
		assert.Equal(t, "a", rows[1][3])

		// another day: nothing but the header
		assert.Len(t, export(reportQuery(org, day.AddDate(0, 0, -3), day.AddDate(0, 0, -2))), 1)

		stop := errors.New("client went away")
		n := 0
		err = stats.ExportConversions(ctx, reportQuery(org, day, day), func([]string) error {
			n++
			if n == 2 {
				return stop
			}
			return nil
		})
		assert.ErrorIs(t, err, stop)
		err = stats.ExportConversions(ctx, reportQuery(org, day, day), func([]string) error { return fmt.Errorf("header: %w", stop) })
		assert.ErrorIs(t, err, stop)
	})
}
