package shorturl

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/campaign"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/test/db"
)

// A full campaign fails only its own rows: unlike the org-wide quota it does not stop the import, so
// later rows outside the campaign are still created. The dry run projects the same outcome.
func TestBulkCreatePerCampaignQuota(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "PerCamp", 0)
		ent, err := entitlement.For(ctx, 0)
		require.NoError(t, err)
		perCampaign := ent.MaxURLsPerCampaign
		require.Positive(t, perCampaign)
		require.Greater(t, ent.MaxShortURLs, perCampaign+2, "the org quota must not be what stops this import")
		_, err = service.CreateOwned(ctx, campaign.CreateSQL, []byte(`{"name":"Spring"}`), &org, nil)
		require.NoError(t, err)

		var b strings.Builder
		b.WriteString("target,campaign\n")
		for i := range perCampaign + 1 {
			fmt.Fprintf(&b, "https://camp.example/%d,Spring\n", i)
		}
		b.WriteString("https://free.example/,\n")
		rows := parseRows(t, b.String())

		for _, dry := range []bool{true, false} {
			res, err := BulkCreate(ctx, rows, BulkOptions{OrgID: org, DryRun: dry})
			require.NoError(t, err)
			ok := ImportOK
			if !dry {
				ok = ImportCreated
			}
			for i := range perCampaign {
				assert.Equal(t, ok, res[i].Status, "dry=%v row %d", dry, res[i].Row)
			}
			over := res[perCampaign]
			assert.Equal(t, CodePlanLimit, over.Code, "dry=%v", dry)
			assert.Contains(t, over.Reason, "per-campaign")
			assert.Equal(t, ok, res[perCampaign+1].Status, "dry=%v: a per-campaign limit doesn't stop the rest", dry)

			n, err := CountForOrg(ctx, org)
			require.NoError(t, err)
			if dry {
				assert.Zero(t, n, "a dry run creates nothing")
			} else {
				assert.Equal(t, perCampaign+1, n)
			}
		}
	})
}

// Rows that can't be built are reported with their own code and never reach the create path; keys and
// targets over the column sizes are refused per row (not a DB error for the whole import).
func TestBulkCreateRowErrors(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Rows", 1) // custom keys
		long := "https://long.example/" + strings.Repeat("p", MaxTargetLen)
		csv := "target,key,validFrom,totalLimit\n" +
			"https://ok.example/,,,\n" +
			"https://date.example/,,someday,\n" +
			",keyonly,,\n" +
			"ftp://files.example/x,,,\n" +
			"https://key.example/," + strings.Repeat("k", MaxKeyLen+1) + ",,\n" +
			"https://key.example/," + strings.Repeat("k", MaxKeyLen) + ",,\n" +
			long + ",,,\n" +
			"https://neg.example/,,,-5\n"
		rows := parseRows(t, csv)
		res, err := BulkCreate(ctx, rows, BulkOptions{OrgID: org})
		require.NoError(t, err)
		assert.Equal(t, []string{"created", "error:invalid", "error:invalid_url", "error:invalid_url", "error:invalid", "created", "error:invalid", "error:invalid"}, statuses(res))
		assert.Contains(t, res[1].Reason, "someday")
		assert.Contains(t, res[2].Reason, "empty")
		n, err := CountForOrg(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, 2, n)
	})
}

// Two campaigns sharing a name (case-insensitively) can't be picked by name — the row asks for the id —
// while the id still works.
func TestBulkCreateAmbiguousCampaign(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Ambig", 1)
		a, err := service.CreateOwned(ctx, campaign.CreateSQL, []byte(`{"name":"Promo"}`), &org, nil)
		require.NoError(t, err)
		_, err = service.CreateOwned(ctx, campaign.CreateSQL, []byte(`{"name":"promo"}`), &org, nil)
		require.NoError(t, err)

		res, err := BulkCreate(ctx, parseRows(t, "target,campaign\nhttps://a.example/,PROMO\nhttps://b.example/,"+a.ID.String()+"\n"), BulkOptions{OrgID: org, DryRun: true})
		require.NoError(t, err)
		assert.Equal(t, []string{"error:not_found", "ok"}, statuses(res))
		assert.Contains(t, res[0].Reason, "use the campaign id")
	})
}
