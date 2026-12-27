package httpapi_test

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// doStatus sends a raw (possibly malformed) body.
func doStatus(t *testing.T, method, path, token, org, body string) int {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if org != "" {
		req.Header.Set("X-Org-Id", org)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// TestNotificationDeliveriesAPI: a delivery the receiver refuses is failed for good; members see it
// (with its event), only admins retry it, and the retry is delivered.
func TestNotificationDeliveriesAPI(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		setPlan(t, org, 2)
		bob := joinOrg(t, alice, org, "bob@notify.test", "member")
		rcv := newHookReceiver(t)
		rcv.status = http.StatusGone // a 4xx other than 408/429: permanent
		status, sub := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Hook", "eventTypes": []string{"link.created"}, "preset": "generic", "target": map[string]any{"url": rcv.URL}})
		require.Equal(t, http.StatusCreated, status, sub)
		subID := sub["id"].(string)

		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"key": "notif-retry", "target": "https://example.com/r"})
		require.Equal(t, http.StatusCreated, status)
		drainNotifications(t)
		require.Len(t, rcv.got(), 1)

		status, list := do(t, http.MethodGet, "/notifications/subscriptions/"+subID+"/deliveries?status=failed", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		ds := list["deliveries"].([]any)
		require.Len(t, ds, 1)
		d := ds[0].(map[string]any)
		assert.Equal(t, "failed", d["status"])
		assert.EqualValues(t, http.StatusGone, d["lastStatusCode"])
		assert.Nil(t, d["event"], "lists carry no event body")
		did := d["id"].(string)

		// one delivery, with its event; another org can't see it
		status, one := do(t, http.MethodGet, "/notifications/deliveries/"+did, bob, org, nil)
		require.Equal(t, http.StatusOK, status, one)
		assert.Equal(t, did, one["id"])
		assert.Equal(t, "link.created", one["event"].(map[string]any)["type"])
		carol := login(t, "carol@notify.test")
		carolOrg := createOrg(t, carol, "Other")
		status, _ = do(t, http.MethodGet, "/notifications/deliveries/"+did, carol, carolOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _ = do(t, http.MethodPost, "/notifications/deliveries/"+did+"/retry", carol, carolOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// paging: nothing before a time in the past; a malformed time or limit is refused
		past := url.QueryEscape(time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano))
		status, list = do(t, http.MethodGet, "/notifications/subscriptions/"+subID+"/deliveries?before="+past, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, list["deliveries"])
		future := url.QueryEscape(time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano))
		status, list = do(t, http.MethodGet, "/notifications/subscriptions/"+subID+"/deliveries?limit=5&before="+future, bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, list["deliveries"], 1)
		status, _ = do(t, http.MethodGet, "/notifications/subscriptions/"+subID+"/deliveries?before=yesterday", bob, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/notifications/subscriptions/"+subID+"/deliveries?limit=lots", bob, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/notifications/subscriptions/not-a-uuid/deliveries", bob, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// retry: admin only
		status, _ = do(t, http.MethodPost, "/notifications/deliveries/"+did+"/retry", bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		rcv.mu.Lock()
		rcv.status = http.StatusOK
		rcv.mu.Unlock()
		status, re := do(t, http.MethodPost, "/notifications/deliveries/"+did+"/retry", alice, org, nil)
		require.Equal(t, http.StatusOK, status, re)
		assert.Equal(t, "pending", re["status"])
		drainNotifications(t)
		require.Len(t, rcv.got(), 2)
		_, one = do(t, http.MethodGet, "/notifications/deliveries/"+did, bob, org, nil)
		assert.Equal(t, "succeeded", one["status"])

		// a delivery that is not finished (or unknown) can't be retried
		status, _ = do(t, http.MethodPost, "/notifications/deliveries/"+uuid.Must(uuid.NewV4()).String()+"/retry", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}

func TestNotificationAPIRefusesBadInput(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		status, sub := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Hook", "eventTypes": []string{"link.created"}, "preset": "generic", "target": map[string]any{"url": "https://example.com/h"}})
		require.Equal(t, http.StatusCreated, status, sub)
		id := sub["id"].(string)

		for _, tc := range []struct{ method, path string }{
			{http.MethodPost, "/notifications/subscriptions"},
			{http.MethodPut, "/notifications/subscriptions/" + id},
			{http.MethodPost, "/notifications/preview"},
		} {
			assert.Equal(t, http.StatusBadRequest, doStatus(t, tc.method, tc.path, alice, org, `{"name":`), "%s %s", tc.method, tc.path)
		}
		assert.Equal(t, http.StatusBadRequest, doStatus(t, http.MethodPut, "/notifications/subscriptions/nope", alice, org, `{}`))

		// updating an unknown subscription
		status, _ = do(t, http.MethodPut, "/notifications/subscriptions/"+uuid.Must(uuid.NewV4()).String(), alice, org, map[string]any{
			"name": "x", "eventTypes": []string{"link.created"}, "preset": "generic", "target": map[string]any{"url": "https://example.com/h"}})
		assert.Equal(t, http.StatusNotFound, status)

		// a CEL filter or jq transform that does not compile is a validation error
		status, _ = do(t, http.MethodPut, "/notifications/subscriptions/"+id, alice, org, map[string]any{
			"name": "x", "eventTypes": []string{"link.created"}, "preset": "generic", "filter": "data.link.key ==", "target": map[string]any{"url": "https://example.com/h"}})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPost, "/notifications/preview", alice, org, map[string]any{"eventType": "no.such.event", "preset": "generic"})
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

// A link.created event names the link's campaign; a form.submitted event carries the page URL the form
// was posted from (its Referer, without the query).
func TestNotificationEventDetails(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		setPlan(t, org, 2)
		rcv := newHookReceiver(t)
		status, _ := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "All", "eventTypes": []string{"link.created", "form.submitted"}, "preset": "generic", "target": map[string]any{"url": rcv.URL}})
		require.Equal(t, http.StatusCreated, status)

		status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Spring sale"})
		require.Equal(t, http.StatusCreated, status, camp)
		status, link := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"key": "notif-camp", "target": "https://example.com/c",
			"campaignId": camp["id"], "dailyLimit": 10})
		require.Equal(t, http.StatusCreated, status, link)

		pageID := formPage(t, alice, org, map[string]any{})
		form := url.Values{"name": {"Grace"}}
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/landingpages/"+pageID+"/submit", strings.NewReader(form.Encode()))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "https://pages.example.com/contact?utm_source=mail#top")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)

		drainNotifications(t)
		all := strings.Join(rcv.got(), "\n")
		assert.Contains(t, all, `"campaignId":"`+camp["id"].(string)+`"`)
		assert.Contains(t, all, `"campaignName":"Spring sale"`)
		assert.Contains(t, all, `"dailyLimit":10`)
		assert.NotContains(t, all, `"totalLimit"`, "no limit is left out, not shown as MaxInt32")
		assert.Contains(t, all, `"url":"https://pages.example.com/contact"`)
	})
}

func TestPageSubmissionsListErrors(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		pageID := formPage(t, alice, org, map[string]any{})
		status, _ := do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions?before=never", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions?limit=-x", alice, org, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodGet, "/landingpages/"+uuid.Must(uuid.NewV4()).String()+"/submissions", alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// another org's page is not found either
		carol := login(t, "carol@notify.test")
		carolOrg := createOrg(t, carol, "Other")
		status, _ = do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions", carol, carolOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)
	})
}
