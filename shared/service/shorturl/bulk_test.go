package shorturl

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	sdb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/campaign"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var bulkTables = append([]string{"organization", "customer", "membership", "campaign", "blocked_attempt", "protected_entry"}, statsTables...)

func newOrg(t *testing.T, name string, plan int) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	org, err := service.Create(ctx, organization.CreateSQL, []byte(fmt.Sprintf(`{"name":%q}`, name)))
	require.NoError(t, err)
	if plan > 0 {
		_, err = organization.SetPlan(ctx, org.ID, plan)
		require.NoError(t, err)
	}
	return org.ID
}

func parseRows(t *testing.T, csv string) []ImportRow {
	t.Helper()
	p, err := ParseImportCSV([]byte(csv), nil)
	require.NoError(t, err)
	return p.Rows
}

func statuses(res []ImportResult) []string {
	out := make([]string, len(res))
	for i, r := range res {
		out[i] = r.Status
		if r.Code != "" {
			out[i] += ":" + r.Code
		}
	}
	return out
}

const mixedCSV = `target,key
https://good.example/1,first
not a url,
https://good.example/2,first
https://g00gle.com/login,
https://good.example/3,
https://good.example/4,bad key
`

var mixedWant = []string{"%s", "error:invalid_url", "error:key_duplicate", "error:blocked", "%s", "error:invalid"}

func want(ok string) []string {
	out := make([]string, len(mixedWant))
	for i, w := range mixedWant {
		out[i] = strings.ReplaceAll(w, "%s", ok)
	}
	return out
}

// A dry run reports every row but writes nothing; the real import then creates exactly the OK rows.
func TestBulkCreateDryRunThenPartialSuccess(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Bulk", 1)
		rows := parseRows(t, mixedCSV)

		res, err := BulkCreate(ctx, rows, BulkOptions{OrgID: org, DryRun: true})
		require.NoError(t, err)
		assert.Equal(t, want(ImportOK), statuses(res))
		assert.Equal(t, []int{2, 3, 4, 5, 6, 7}, []int{res[0].Row, res[1].Row, res[2].Row, res[3].Row, res[4].Row, res[5].Row})
		assert.Contains(t, res[2].Reason, "line 2")
		n, err := CountForOrg(ctx, org)
		require.NoError(t, err)
		assert.Zero(t, n, "a dry run creates nothing")

		res, err = BulkCreate(ctx, rows, BulkOptions{OrgID: org})
		require.NoError(t, err)
		assert.Equal(t, want(ImportCreated), statuses(res))
		assert.Equal(t, "first", res[0].Key)
		require.NotNil(t, res[4].Link)
		assert.NotEmpty(t, res[4].Key, "a generated key is reported")
		assert.Equal(t, org, *res[4].Link.OrganizationID)
		n, err = CountForOrg(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, 2, n)

		// a retry: the keyed row is "exists" (no double); the key-less row is created again
		res, err = BulkCreate(ctx, rows, BulkOptions{OrgID: org})
		require.NoError(t, err)
		assert.Equal(t, ImportExists, res[0].Status)
		assert.Equal(t, ImportCreated, res[4].Status)
		n, err = CountForOrg(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, 3, n)
	})
}

// A key owned by another org (or pointing elsewhere) is "taken", not "exists".
func TestBulkCreateKeyTaken(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		a, b := newOrg(t, "A", 1), newOrg(t, "B", 1)
		_, err := BulkCreate(ctx, parseRows(t, "target,key\nhttps://a.example/,shared\n"), BulkOptions{OrgID: a})
		require.NoError(t, err)

		res, err := BulkCreate(ctx, parseRows(t, "target,key\nhttps://a.example/,shared\n"), BulkOptions{OrgID: b, DryRun: true})
		require.NoError(t, err)
		assert.Equal(t, []string{"error:key_taken"}, statuses(res))

		res, err = BulkCreate(ctx, parseRows(t, "target,key\nhttps://other.example/,shared\n"), BulkOptions{OrgID: a})
		require.NoError(t, err)
		assert.Equal(t, []string{"error:key_taken"}, statuses(res))
	})
}

// The org-wide quota stops the import: rows past it are plan_limit — in the dry run (projected) and
// the real import alike — and custom keys are refused on a plan without them.
func TestBulkCreatePlanLimitStop(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Free", 0)
		ent, err := entitlement.For(ctx, 0)
		require.NoError(t, err)
		quota := ent.MaxShortURLs
		require.Positive(t, quota)

		var b strings.Builder
		b.WriteString("target,key\nhttps://k.example/,vanity\n")
		for i := range quota + 2 {
			fmt.Fprintf(&b, "https://q.example/%d,\n", i)
		}
		rows := parseRows(t, b.String())

		for _, dry := range []bool{true, false} {
			res, err := BulkCreate(ctx, rows, BulkOptions{OrgID: org, DryRun: dry})
			require.NoError(t, err)
			assert.Equal(t, "error:forbidden", statuses(res)[0], "custom key on the free plan")
			okStatus := ImportOK
			if !dry {
				okStatus = ImportCreated
			}
			for i, r := range res[1:] {
				if i < quota {
					assert.Equal(t, okStatus, r.Status, "row %d", r.Row)
				} else {
					assert.Equal(t, CodePlanLimit, r.Code, "row %d", r.Row)
					assert.Contains(t, r.Reason, "quota")
				}
			}
		}
		n, err := CountForOrg(ctx, org)
		require.NoError(t, err)
		assert.Equal(t, quota, n)
	})
}

// A campaign cell resolves by name (case-insensitive) or id within the org; the default campaign
// applies to rows without one; an unknown campaign fails its row.
func TestBulkCreateCampaigns(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Camp", 1)
		spring, err := service.CreateOwned(ctx, campaign.CreateSQL, []byte(`{"name":"Spring"}`), &org, nil)
		require.NoError(t, err)
		fall, err := service.CreateOwned(ctx, campaign.CreateSQL, []byte(`{"name":"Fall"}`), &org, nil)
		require.NoError(t, err)

		csv := "target,campaign\nhttps://a.example/,spring\nhttps://b.example/," + fall.ID.String() + "\nhttps://c.example/,\nhttps://d.example/,Winter\n"
		res, err := BulkCreate(ctx, parseRows(t, csv), BulkOptions{OrgID: org, DefaultCampaign: &fall.ID})
		require.NoError(t, err)
		assert.Equal(t, []string{"created", "created", "created", "error:not_found"}, statuses(res))
		assert.Equal(t, spring.ID, *res[0].Link.CampaignID)
		assert.Equal(t, fall.ID, *res[1].Link.CampaignID)
		assert.Equal(t, fall.ID, *res[2].Link.CampaignID)

		// another org's campaign is not usable, neither per row nor as the default
		other := newOrg(t, "Other", 1)
		res, err = BulkCreate(ctx, parseRows(t, "target,campaign\nhttps://a.example/,Spring\n"), BulkOptions{OrgID: other})
		require.NoError(t, err)
		assert.Equal(t, []string{"error:not_found"}, statuses(res))
		_, err = BulkCreate(ctx, parseRows(t, "target\nhttps://a.example/\n"), BulkOptions{OrgID: other, DefaultCampaign: &spring.ID})
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}

// A file with many flagged targets logs each but counts as ONE strike toward auto-blocking, so a
// messy spreadsheet can't block a legitimate user (free tolerates 3 strikes).
func TestBulkCreateFlaggedFileIsOneStrike(t *testing.T) {
	db.WithTables(t, bulkTables, func() {
		ctx := context.Background()
		org := newOrg(t, "Strike", 0)
		u, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"bulk@test.io","name":"B"}`))
		require.NoError(t, err)

		var b strings.Builder
		b.WriteString("target\n")
		for i := range 5 {
			fmt.Fprintf(&b, "https://g00gle.com/login%d\n", i)
		}
		res, err := BulkCreate(ctx, parseRows(t, b.String()), BulkOptions{OrgID: org, UserID: &u.ID})
		require.NoError(t, err)
		for _, r := range res {
			assert.Equal(t, CodeBlocked, r.Code)
		}
		status, _, err := customer.StatusOf(ctx, u.ID)
		require.NoError(t, err)
		assert.Equal(t, utils.StatusActive, status)
		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		var strikes, logged int
		require.NoError(t, conn.QueryRow(ctx, "SELECT blocked_attempts FROM customer WHERE id = $1", u.ID).Scan(&strikes))
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM blocked_attempt").Scan(&logged))
		assert.Equal(t, 1, strikes, "one flagged file = one strike")
		assert.Equal(t, 5, logged, "every flagged row is logged for review")
	})
}
