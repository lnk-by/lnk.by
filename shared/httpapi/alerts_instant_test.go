package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/alerts"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/orgchange"
	testdb "github.com/lnk.by/shared/test/db"
)

// usageItems is the caller's usage.full / usage.high inbox items of org, by title.
func usageItems(t *testing.T, token, org string) map[string]map[string]any {
	t.Helper()
	status, page := do(t, http.MethodGet, "/inbox", token, org, nil)
	require.Equal(t, http.StatusOK, status, page)
	out := map[string]map[string]any{}
	for _, it := range page["items"].([]any) {
		item := it.(map[string]any)
		if src := item["source"]; src == alerts.KeyUsageFull || src == alerts.KeyUsageHigh {
			out[item["title"].(string)] = item
		}
	}
	return out
}

// TestInstantAlerts: an action re-checks its organization's alerts right away (orgchange → alerts.Touch),
// without the periodic job: the campaign that reaches the Free plan's limit raises usage.full, deleting
// it — here by a superadmin, whose delete has no organization scope — resolves it.
func TestInstantAlerts(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		ctx := context.Background()
		orgchange.Handle(alerts.Touch)
		defer orgchange.Handle(nil)
		root := login(t, "root@test.io")
		alice := login(t, "alice@instant.test")
		org := createOrg(t, alice, "Instant") // Free: 1 campaign
		defer func() { _ = notify.DeleteOrg(ctx, uuid.FromStringOrNil(org)) }()

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Launch"})
		require.Equal(t, http.StatusCreated, status, camp)
		alerts.Flush()
		drainNotifications(t)
		items := usageItems(t, alice, org)
		require.Contains(t, items, "Campaigns: 1 of 1 used")
		assert.Equal(t, false, items["Campaigns: 1 of 1 used"]["resolved"])
		assert.Contains(t, usageItems(t, root, org), "Campaigns: 1 of 1 used", "a superadmin counts as an admin")

		status, _ = do(t, http.MethodDelete, "/campaigns/"+camp["id"].(string), root, org, nil)
		require.Equal(t, http.StatusNoContent, status)
		alerts.Flush()
		items = usageItems(t, alice, org)
		require.Contains(t, items, "Campaigns: 1 of 1 used")
		assert.Equal(t, true, items["Campaigns: 1 of 1 used"]["resolved"], "resolved by the delete")

		// a failed request touches nothing; neither does a read
		status, _ = do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{})
		require.NotEqual(t, http.StatusCreated, status)
		alerts.Flush()
		drainNotifications(t)
		assert.Equal(t, true, usageItems(t, alice, org)["Campaigns: 1 of 1 used"]["resolved"])
	})
}

// TestInstantAlertsFailingRule: a rule that fails (or panics) during the re-check doesn't affect the action.
func TestInstantAlertsFailingRule(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		orgchange.Handle(alerts.Touch)
		defer orgchange.Handle(nil)
		saved := alerts.Rules
		defer func() { alerts.Rules = saved }()
		var calls int
		alerts.Rules = []alerts.Rule{
			{Name: "broken", Keys: []string{alerts.KeyUsageFull}, Eval: func(context.Context, time.Time, *uuid.UUID) ([]notify.Alert, error) {
				calls++
				return nil, errors.New("boom")
			}},
			{Name: "panics", Keys: []string{alerts.KeyUsageHigh}, Eval: func(context.Context, time.Time, *uuid.UUID) ([]notify.Alert, error) {
				panic("rule bug")
			}},
		}
		alice := login(t, "alice@failing.test")
		org := createOrg(t, alice, "Failing")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Launch"})
		require.Equal(t, http.StatusCreated, status, camp)
		alerts.Flush()
		assert.Equal(t, 1, calls, "the re-check ran and failed")
		status, _ = do(t, http.MethodDelete, "/campaigns/"+camp["id"].(string), alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		alerts.Flush()
		assert.Equal(t, 2, calls)
	})
}
