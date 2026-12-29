package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/audit"
	testdb "github.com/lnk.by/shared/test/db"
)

type auditStatsBody struct {
	WindowDays int    `json:"windowDays"`
	WindowFrom string `json:"windowFrom"`
	Totals     struct {
		Calls    int `json:"calls"`
		Failures int `json:"failures"`
		Tokens   int `json:"tokens"`
	} `json:"totals"`
	Previous *struct {
		Totals struct {
			Calls int `json:"calls"`
		} `json:"totals"`
	} `json:"previous"`
	Dims   map[string]map[string]int `json:"dims"`
	Series *struct {
		Dim    string   `json:"dim"`
		Values []string `json:"values"`
	} `json:"series"`
}

func auditStats(t *testing.T, path, token string) (int, auditStatsBody, string) {
	t.Helper()
	status, _, raw := doReq(t, http.MethodGet, path, token, "", nil, nil)
	var body auditStatsBody
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	}
	return status, body, string(raw)
}

// API usage analytics: the audit log's scoping (admins of the organization, its plan window, support masked;
// the platform for superadmins), filters, series and the comparison.
func TestAuditStats(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		bob := login(t, "bob@audit.test")
		other := createOrg(t, bob, "Other")
		root := login(t, "root@test.io")
		day := time.Now().UTC().Format(time.DateOnly)
		q := "?tz=UTC&from=" + time.Now().UTC().AddDate(0, 0, -59).Format(time.DateOnly) + "&to=" + day

		// Free plan: no audit view, so no analytics either
		status, _, _ := auditStats(t, "/organizations/"+other+"/audit/stats"+q, bob)
		assert.Equal(t, http.StatusForbidden, status)
		setPlan(t, org, 1) // Starter: 30 days

		// calls in Acme: two creates and a failing update by alice, a create by support, one by an API token
		for _, n := range []string{"A", "B"} {
			status, _ := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": n})
			require.Equal(t, http.StatusCreated, status)
		}
		status, _, _ = doReq(t, http.MethodPut, "/campaigns/"+uuid.Must(uuid.NewV4()).String(), alice, org, map[string]string{"name": "x"}, nil)
		require.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/campaigns", root, org, map[string]string{"name": "Support"})
		require.Equal(t, http.StatusCreated, status)
		status, created := do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI bot"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/shorturls", created["token"].(string), "", map[string]string{"target": "https://example.com/tok"})
		require.Equal(t, http.StatusCreated, status)
		// Other: one call
		status, _ = do(t, http.MethodPost, "/campaigns", bob, other, map[string]string{"name": "Theirs"})
		require.Equal(t, http.StatusCreated, status)
		// an old entry in Acme, beyond the 30-day window
		orgID := uuid.FromStringOrNil(org)
		audit.Log(context.Background(), audit.Entry{Action: "campaign.created", OrgID: &orgID, Route: "POST /campaigns",
			OccurredAt: time.Now().Add(-40 * 24 * time.Hour), Actor: &audit.Actor{Kind: audit.ActorSystem, System: "test"}})

		// explicit entries now carry the request's route too
		es := auditEntries(t, "action=campaign.created&org="+org)
		require.NotEmpty(t, es)
		assert.Equal(t, "POST /campaigns", es[0]["route"])

		// no access: a plain member, another organization's admin, a non-superadmin on the platform view
		dave := joinOrg(t, alice, org, "dave@audit.test", "member")
		status, _, _ = auditStats(t, "/organizations/"+org+"/audit/stats"+q, dave)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = auditStats(t, "/organizations/"+org+"/audit/stats"+q, bob)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = auditStats(t, "/audit/stats"+q, alice)
		assert.Equal(t, http.StatusForbidden, status)

		// the admin's view: their organization only, within the window, support masked
		status, s, raw := auditStats(t, "/organizations/"+org+"/audit/stats"+q, alice)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Equal(t, 30, s.WindowDays)
		assert.NotEmpty(t, s.WindowFrom, "a 60-day range is cut to the 30-day window")
		calls := s.Totals.Calls
		assert.Equal(t, 1, s.Totals.Failures)
		assert.Equal(t, 1, s.Totals.Tokens)
		assert.Equal(t, 1, s.Dims["kind"]["api_token"])
		assert.Equal(t, 1, s.Dims["token"]["CI bot"])
		support := s.Dims["actor"]["(support)"] // the campaign, and the plan change by the superadmin (setPlan)
		assert.Positive(t, support)
		assert.NotContains(t, s.Dims["actor"], "root@test.io")
		assert.NotContains(t, s.Dims["actor"], "bob@audit.test")
		assert.NotContains(t, s.Dims["actor"], "test", "the old entry is outside the window")
		assert.Equal(t, 1, s.Dims["route"]["PUT /campaigns/:id"])
		assert.Equal(t, 1, s.Dims["statusClass"]["4xx"])
		assert.NotContains(t, s.Dims, "org")

		// the superadmin on the organization: everything, unmasked, no window
		status, s, raw = auditStats(t, "/organizations/"+org+"/audit/stats"+q, root)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Equal(t, -1, s.WindowDays)
		assert.Equal(t, calls+1, s.Totals.Calls)
		assert.Equal(t, support, s.Dims["actor"]["root@test.io"])
		status, s2, raw := auditStats(t, "/audit/stats"+q+"&org="+org, root)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Equal(t, s.Totals, s2.Totals)

		// the platform: every organization, with the organization breakdown
		status, s, raw = auditStats(t, "/audit/stats"+q, root)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Positive(t, s.Dims["org"]["Other"])
		assert.Positive(t, s.Dims["org"]["Acme"])

		// filters, series, comparison
		week := "?tz=UTC&from=" + time.Now().UTC().AddDate(0, 0, -6).Format(time.DateOnly) + "&to=" + day
		fq := week + "&filter=" + url.QueryEscape("kind:user") + "&filter=" + url.QueryEscape("result:failure") + "&series=route&compare=previous"
		status, s, raw = auditStats(t, "/organizations/"+org+"/audit/stats"+fq, alice)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Equal(t, 1, s.Totals.Calls)
		require.NotNil(t, s.Series)
		assert.Equal(t, "route", s.Series.Dim)
		assert.Equal(t, []string{"PUT /campaigns/:id"}, s.Series.Values)
		require.NotNil(t, s.Previous, "the week before is inside the 30-day window")
		assert.Equal(t, 0, s.Previous.Totals.Calls)
		// a period wholly before the window has no comparison
		status, s, raw = auditStats(t, "/organizations/"+org+"/audit/stats"+q+"&compare=previous", alice)
		require.Equal(t, http.StatusOK, status, raw)
		assert.Nil(t, s.Previous)

		// bad requests
		for _, bad := range []string{q + "&filter=nope:x", q + "&filter=org:Acme", q + "&series=nope", "?tz=Nowhere/Land", "?from=yesterday"} {
			status, _, _ = auditStats(t, "/organizations/"+org+"/audit/stats"+bad, alice)
			assert.Equal(t, http.StatusBadRequest, status, bad)
		}
		status, _, _ = auditStats(t, "/audit/stats?org=not-a-uuid", root)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
