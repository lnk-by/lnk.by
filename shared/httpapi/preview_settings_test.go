package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
)

// An organization's automatic preview-refresh policy: any member reads it, an org admin or a superadmin
// sets it; out-of-range values and intervals faster than the plan allows are refused with 400.
func TestPreviewSettings(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role", "sealed_context"}, func() {
		alice := login(t, "alice@prs.test")
		org := createOrg(t, alice, "PRSCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@prs.test", "member")
		setPlan(t, org, 1) // Starter: at most weekly
		dave := login(t, "dave@prs.test")
		daveOrg := createOrg(t, dave, "DaveCorp")
		root := login(t, "root@test.io")
		path := "/organizations/" + org + "/preview-settings"

		status, ps := do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"refreshDays": nil, "platformDefaultDays": float64(7), "planMinDays": float64(7), "effectiveDays": float64(7)}, ps)

		status, _ = do(t, http.MethodPut, path, bob, org, map[string]any{"refreshDays": 60})
		assert.Equal(t, http.StatusForbidden, status, "a member can't change it")
		for _, m := range []string{http.MethodGet, http.MethodPut} {
			status, _ = do(t, m, path, dave, daveOrg, map[string]any{"refreshDays": 60})
			assert.Equalf(t, http.StatusForbidden, status, "%s by a non-member", m)
		}

		for _, bad := range []any{-1, 366, "weekly", 3} {
			status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": bad})
			assert.Equalf(t, http.StatusBadRequest, status, "%v", bad)
		}
		status, body := do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": 3})
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, body["error"], "at most every 7 days")

		status, ps = do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": 60})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(60), ps["effectiveDays"])
		status, ps = do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": 0})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(0), ps["effectiveDays"], "off")
		status, ps = do(t, http.MethodPut, path, root, "", map[string]any{"refreshDays": 90})
		require.Equal(t, http.StatusOK, status, "a superadmin may set it")
		assert.Equal(t, float64(90), ps["refreshDays"])
		status, ps = do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": nil})
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, ps["refreshDays"])
		assert.Equal(t, float64(7), ps["effectiveDays"])

		// a plan allowing daily refresh
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"previewRefreshMinDays": 1})
		require.Equal(t, http.StatusOK, status)
		status, ps = do(t, http.MethodPut, path, alice, org, map[string]any{"refreshDays": 1})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), ps["effectiveDays"])
	})
}

// A link's "keep this preview" choice: in the preview state, set by the creator or an org admin with
// PUT /shorturls/{id}/preview; a body with only autoRefresh keeps the custom values.
func TestPreviewAutoRefreshFlag(t *testing.T) {
	defer landingpage.SetStore(landingpage.SetStore(landingpage.NewFileStore(t.TempDir())))
	testdb.WithTables(t, previewOverrideTables, func() {
		alice := login(t, "alice@par.test")
		org := createOrg(t, alice, "PARCorp")
		openSeats(t, alice, org)
		bob := joinOrg(t, alice, org, "bob@par.test", "member")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://preview-par.invalid/x"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)
		require.Eventually(t, func() bool {
			return testdb.ScanInt(t, `SELECT count(*) FROM link_preview WHERE key = $1`, key) == 1
		}, 10*time.Second, 50*time.Millisecond)
		path := "/shorturls/" + key + "/preview"

		status, st := do(t, http.MethodGet, path, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, st["autoRefresh"])
		assert.Equal(t, true, st["refreshable"])
		assert.Equal(t, float64(7), st["refreshDays"], "the platform default")
		assert.NotNil(t, st["checkedAt"])
		assert.NotNil(t, st["nextRefreshAt"])

		status, _ = do(t, http.MethodPut, path, bob, org, map[string]any{"autoRefresh": false})
		assert.Equal(t, http.StatusForbidden, status)

		status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"title": "Mine"})
		require.Equal(t, http.StatusOK, status)
		status, st = do(t, http.MethodPut, path, alice, org, map[string]any{"autoRefresh": false})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, st["autoRefresh"])
		assert.Equal(t, "Mine", st["custom"].(map[string]any)["title"], "autoRefresh alone keeps the custom values")

		status, st = do(t, http.MethodPut, path, alice, org, map[string]any{"title": "", "autoRefresh": true})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, st["autoRefresh"])
		assert.Empty(t, st["custom"].(map[string]any)["title"])

		status, _ = do(t, http.MethodPut, path, alice, org, map[string]any{"autoRefresh": "no"})
		assert.Equal(t, http.StatusBadRequest, status)
	})
}
