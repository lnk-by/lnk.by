package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var notifyTables = []string{"customer", "organization", "membership", "platform_role", "landingpage", "form_submission", "shorturl", "campaign"}

// hookReceiver records what it is sent.
type hookReceiver struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	hdrs   []http.Header
	status int
	delay  time.Duration
}

func newHookReceiver(t *testing.T) *hookReceiver {
	h := &hookReceiver{status: 200}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.bodies = append(h.bodies, string(b))
		h.hdrs = append(h.hdrs, r.Header.Clone())
		status, delay := h.status, h.delay
		h.mu.Unlock()
		time.Sleep(delay)
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hookReceiver) got() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.bodies...)
}

func drainNotifications(t *testing.T) {
	t.Helper()
	_, err := notify.DrainOnce(context.Background())
	require.NoError(t, err)
}

func pending(t *testing.T, org string) map[string]int {
	t.Helper()
	p, err := notify.Pending(context.Background(), uuid.FromStringOrNil(org))
	require.NoError(t, err)
	return p
}

func TestNotificationSubscriptionsAPI(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		bob := joinOrg(t, alice, org, "bob@notify.test", "member")

		status, body := do(t, http.MethodGet, "/notifications/presets", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, body["presets"], 5)
		status, body = do(t, http.MethodGet, "/notifications/event-types", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, body["eventTypes"], len(notify.EventTypes))

		in := map[string]any{"name": "Ops hook", "eventTypes": []string{"link.created"}, "preset": "generic",
			"target": map[string]any{"url": "https://example.com/hook?key=s3cr3t", "headers": map[string]string{"Authorization": "Bearer t0k3n"}}}

		// validation
		status, _ = do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{"name": "x"})
		assert.Equal(t, http.StatusBadRequest, status)

		// a member can't create, an admin can; the secret comes back once
		status, _ = do(t, http.MethodPost, "/notifications/subscriptions", bob, org, in)
		assert.Equal(t, http.StatusForbidden, status)
		status, created := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, in)
		require.Equal(t, http.StatusCreated, status, created)
		assert.True(t, strings.HasPrefix(created["secret"].(string), "whsec_"))
		id := created["id"].(string)

		// members read; no secrets in lists
		status, list := do(t, http.MethodGet, "/notifications/subscriptions", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		raw, _ := json.Marshal(list)
		assert.NotContains(t, string(raw), "s3cr3t")
		assert.NotContains(t, string(raw), "t0k3n")
		assert.NotContains(t, string(raw), "whsec_")
		assert.EqualValues(t, 1, list["used"])
		assert.EqualValues(t, 1, list["limit"], "Free plan: one subscription")

		// the plan limit
		status, _ = do(t, http.MethodPost, "/notifications/subscriptions", alice, org, in)
		assert.Equal(t, http.StatusForbidden, status)

		// update keeps masked secrets
		sub := list["subscriptions"].([]any)[0].(map[string]any)
		sub["name"] = "Renamed"
		status, upd := do(t, http.MethodPut, "/notifications/subscriptions/"+id, alice, org, sub)
		require.Equal(t, http.StatusOK, status, upd)
		assert.Equal(t, "Renamed", upd["name"])
		assert.Equal(t, notify.Masked, upd["target"].(map[string]any)["headers"].(map[string]any)["Authorization"])


		// rotate (admin), preview (member)
		status, rot := do(t, http.MethodPost, "/notifications/subscriptions/"+id+"/rotate-secret", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.NotEqual(t, created["secret"], rot["secret"])
		status, prev := do(t, http.MethodPost, "/notifications/preview", bob, org, map[string]any{"eventType": "form.submitted", "preset": "slack"})
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, string(must(json.Marshal(prev["output"]))), "New submission on Contact us")

		// another org sees nothing
		carol := login(t, "carol@notify.test")
		carolOrg := createOrg(t, carol, "Other")
		status, _ = do(t, http.MethodGet, "/notifications/subscriptions/"+id, carol, carolOrg, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// deliveries list, delete
		status, ds := do(t, http.MethodGet, "/notifications/subscriptions/"+id+"/deliveries", bob, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, ds["deliveries"])
		status, _ = do(t, http.MethodDelete, "/notifications/subscriptions/"+id, bob, org, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodDelete, "/notifications/subscriptions/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
	})
}

func must[T any](v T, _ error) T { return v }

func TestNotificationSendTest(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		rcv := newHookReceiver(t)
		status, created := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Hook", "eventTypes": []string{"link.created"}, "preset": "generic", "target": map[string]any{"url": rcv.URL}})
		require.Equal(t, http.StatusCreated, status)
		status, d := do(t, http.MethodPost, "/notifications/subscriptions/"+created["id"].(string)+"/test", alice, org, nil)
		require.Equal(t, http.StatusOK, status, d)
		assert.Equal(t, "succeeded", d["status"])
		require.Len(t, rcv.got(), 1)
		assert.Contains(t, rcv.got()[0], `"type":"notification.test"`)
	})
}

func TestLinkEventsArePublished(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		setPlan(t, org, 2)
		rcv := newHookReceiver(t)
		status, _ := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Links", "eventTypes": []string{"link.created", "link.updated", "link.deleted"}, "preset": "generic", "target": map[string]any{"url": rcv.URL}})
		require.Equal(t, http.StatusCreated, status)

		status, link := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"key": "notif-link", "target": "https://example.com/a"})
		require.Equal(t, http.StatusCreated, status, link)
		link["target"] = "https://example.com/b"
		status, _ = do(t, http.MethodPut, "/shorturls/notif-link", alice, org, link)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodDelete, "/shorturls/notif-link", alice, org, nil)
		require.Equal(t, http.StatusNoContent, status)

		assert.Equal(t, map[string]int{"link.created": 1, "link.updated": 1, "link.deleted": 1}, pending(t, org))
		drainNotifications(t)
		got := rcv.got()
		require.Len(t, got, 3)
		all := strings.Join(got, "\n")
		assert.Contains(t, all, `"previous":{"key":"notif-link"`)
		assert.Contains(t, all, `"email":"alice@notify.test"`)
		assert.Contains(t, all, `"shortUrl":"`)
	})
}

// TestRedirectDoesNotWaitForNotifications: a click of a subscribed link is enqueued with the counters,
// and the redirect never calls a receiver (here a receiver that would take 3s).
func TestRedirectDoesNotWaitForNotifications(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		setPlan(t, org, 2)
		rcv := newHookReceiver(t)
		rcv.delay = 3 * time.Second
		status, _ := do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Clicks", "eventTypes": []string{"link.clicked", "link.limit_reached"}, "preset": "generic", "target": map[string]any{"url": rcv.URL}})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"key": "notif-click", "target": "https://example.com/", "totalLimit": 2})
		require.Equal(t, http.StatusCreated, status)

		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for i := 0; i < 3; i++ {
			start := time.Now()
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/go/notif-click?qr=flyer&utm_source=news", nil)
			req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1")
			resp, err := client.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			if i < 2 {
				assert.Equal(t, http.StatusFound, resp.StatusCode)
			} else {
				assert.Equal(t, http.StatusTooManyRequests, resp.StatusCode, "the limit of 2 is used up")
			}
			assert.Less(t, time.Since(start), time.Second, "no synchronous delivery on the redirect")
		}
		assert.Empty(t, rcv.got())
		// two clicks, and the limit used up once (by the 2nd click; the refused 3rd adds nothing)
		assert.Equal(t, map[string]int{"link.clicked": 2, "link.limit_reached": 1}, pending(t, org))
	})
}

func formPage(t *testing.T, token, org string, config map[string]any) string {
	t.Helper()
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	t.Cleanup(func() { landingpage.SetStore(prev) })
	status, page := do(t, http.MethodPost, "/landingpages", token, org, map[string]any{"name": "Contact", "template": "form", "configuration": config})
	require.Equal(t, http.StatusCreated, status, page)
	return page["id"].(string)
}

func submit(t *testing.T, pageID string, vals url.Values) (int, string) {
	t.Helper()
	resp, err := http.PostForm(srv.URL+"/landingpages/"+pageID+"/submit", vals)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestFormSubmissionsStoredAndRelayed(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		setPlan(t, org, 1) // form relay is a paid feature
		rcv := newHookReceiver(t)
		pageID := formPage(t, alice, org, map[string]any{"action": rcv.URL + "/crm", "method": "POST", "headers": "Authorization: Bearer crm-key"})

		status, html := submit(t, pageID, url.Values{"name": {"Grace"}, "topics": {"a", "b"}, "note": {"=HYPERLINK(1)"}})
		assert.Equal(t, http.StatusOK, status)
		assert.Contains(t, html, "Thank you")

		// stored, and the relay is queued (not sent on the visitor's request)
		assert.Empty(t, rcv.got())
		assert.Equal(t, map[string]int{"form.submitted": 1}, pending(t, org))
		drainNotifications(t)
		got := rcv.got()
		require.Len(t, got, 1)
		vals, _ := url.ParseQuery(got[0])
		assert.Equal(t, "Grace", vals.Get("name"))
		assert.Equal(t, []string{"a", "b"}, vals["topics"])
		assert.Equal(t, "Bearer crm-key", rcv.hdrs[0].Get("Authorization"))

		status, list := do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, list["total"])
		s := list["submissions"].([]any)[0].(map[string]any)
		assert.Equal(t, "Grace", s["fields"].(map[string]any)["name"])
		assert.Equal(t, "succeeded", s["relay"].(map[string]any)["status"])

		// the receiver is down: the visitor still gets the thank-you, the delivery waits for a retry
		rcv.mu.Lock()
		rcv.status = 503
		rcv.mu.Unlock()
		status, html = submit(t, pageID, url.Values{"name": {"Ada"}})
		assert.Equal(t, http.StatusOK, status)
		assert.Contains(t, html, "Thank you")
		drainNotifications(t)
		_, list = do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions", alice, org, nil)
		assert.EqualValues(t, 2, list["total"])
		newest := list["submissions"].([]any)[0].(map[string]any)
		assert.Equal(t, "Ada", newest["fields"].(map[string]any)["name"])
		assert.Equal(t, "pending", newest["relay"].(map[string]any)["status"], "retried later")

		// CSV export: one column per field; formulas neutralized
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/landingpages/"+pageID+"/submissions?format=csv", nil)
		req.Header.Set("Authorization", "Bearer "+alice)
		req.Header.Set("X-Org-Id", org)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		csvBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, "text/csv; charset=utf-8", resp.Header.Get("Content-Type"))
		assert.True(t, strings.HasPrefix(string(csvBody), "submitted_at,name,note,topics\n"), string(csvBody))
		assert.Contains(t, string(csvBody), "'=HYPERLINK(1)")
		assert.Contains(t, string(csvBody), "a; b")

		// delete one, then all
		sid := newest["id"].(string)
		status, _ = do(t, http.MethodDelete, "/landingpages/"+pageID+"/submissions/"+sid, alice, org, nil)
		assert.Equal(t, http.StatusOK, status)
		status, del := do(t, http.MethodDelete, "/landingpages/"+pageID+"/submissions", alice, org, nil)
		assert.Equal(t, http.StatusOK, status)
		assert.EqualValues(t, 1, del["deleted"])
	})
}

func TestFormSubmissionWithoutRelayEntitlement(t *testing.T) {
	testdb.WithTables(t, notifyTables, func() {
		alice := login(t, "alice@notify.test")
		org := createOrg(t, alice, "Notify")
		defer func() { _ = notify.DeleteOrg(context.Background(), uuid.FromStringOrNil(org)) }()
		rcv := newHookReceiver(t)
		// Free plan: no form relay. The Submit URL is ignored, the answers are stored.
		pageID := formPage(t, alice, org, map[string]any{"action": rcv.URL})
		status, _ := submit(t, pageID, url.Values{"name": {"Grace"}})
		assert.Equal(t, http.StatusOK, status)
		assert.Empty(t, pending(t, org), "nothing to deliver: no relay, no subscription")
		drainNotifications(t)
		assert.Empty(t, rcv.got())
		_, list := do(t, http.MethodGet, "/landingpages/"+pageID+"/submissions", alice, org, nil)
		assert.EqualValues(t, 1, list["total"])

		// a Slack-style subscription still gets form.submitted (notifications are their own feature)
		hook := newHookReceiver(t)
		status, _ = do(t, http.MethodPost, "/notifications/subscriptions", alice, org, map[string]any{
			"name": "Forms", "eventTypes": []string{"form.submitted"}, "preset": "generic", "target": map[string]any{"url": hook.URL}})
		require.Equal(t, http.StatusCreated, status)
		submit(t, pageID, url.Values{"name": {"Ada"}})
		drainNotifications(t)
		require.Len(t, hook.got(), 1)
		assert.Contains(t, hook.got()[0], `"fields":{"name":"Ada"}`)
		assert.Contains(t, hook.got()[0], `"name":"Contact"`)
		assert.Empty(t, rcv.got())

		// unknown page
		status, _ = submit(t, uuid.Must(uuid.NewV4()).String(), url.Values{"x": {"y"}})
		assert.Equal(t, http.StatusNotFound, status)
	})
}
