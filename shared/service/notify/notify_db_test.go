package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify/internal/send"
	"github.com/lnk.by/shared/service/notify/internal/store"
	"github.com/lnk.by/shared/service/notify/internal/worker"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		// SendTest uses the shared worker; let it reach httptest receivers on 127.0.0.1
		_ = os.Setenv("NOTIFY_ALLOW_PRIVATE_TARGETS", "true")
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// receiver is an httptest server that records requests and answers with a programmable status.
type receiver struct {
	*httptest.Server
	mu         sync.Mutex
	reqs       []recorded
	status     atomic.Int32
	retryAfter atomic.Value
}

type recorded struct {
	Method string
	Header http.Header
	Body   []byte
	Query  url.Values
}

func newReceiver(t *testing.T) *receiver {
	r := &receiver{}
	r.status.Store(200)
	r.retryAfter.Store("")
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, recorded{Method: req.Method, Header: req.Header.Clone(), Body: b, Query: req.URL.Query()})
		r.mu.Unlock()
		if ra := r.retryAfter.Load().(string); ra != "" {
			w.Header().Set("Retry-After", ra)
		}
		w.WriteHeader(int(r.status.Load()))
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) requests() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recorded(nil), r.reqs...)
}

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newClock() *clock { return &clock{t: time.Now()} }

func newWorker(r *receiver, c *clock, mod func(*worker.Config)) *worker.Worker {
	cfg := worker.Config{Client: r.Client(), Now: c.Now, ClickWindow: time.Minute}
	if mod != nil {
		mod(&cfg)
	}
	return worker.New(cfg)
}

func countRows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

func clean(t *testing.T) {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), `TRUNCATE notify.delivery, notify.outbox, notify.subscription, notify.inbox_read, notify.inbox_item, notify.alert, notify.inbox_mute`)
	require.NoError(t, err)
}

func subscribe(t *testing.T, org uuid.UUID, in SubscriptionInput) *Subscription {
	t.Helper()
	s, err := CreateSubscription(context.Background(), org, nil, in)
	require.NoError(t, err)
	return s
}

func linkEvent(t *testing.T, org uuid.UUID, key string) Event {
	t.Helper()
	e, err := NewEvent(TypeLinkCreated, org, "/shorturls/"+key, LinkData{Link: Link{Key: key, ShortURL: "https://lnk.by/" + key, Target: "https://example.com/" + key}})
	require.NoError(t, err)
	return e
}

func drain(t *testing.T, w *worker.Worker) {
	t.Helper()
	for i := 0; i < 20; i++ {
		n, err := w.RunOnce(context.Background())
		require.NoError(t, err)
		if n == 0 {
			return
		}
	}
}

func deliveriesOf(t *testing.T, org uuid.UUID, subID string) []Delivery {
	t.Helper()
	ds, err := ListDeliveries(context.Background(), org, uuid.FromStringOrNil(subID), "", nil, 200)
	require.NoError(t, err)
	return ds
}

func TestPublishOnlyWhenSomeoneListens(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())

	require.NoError(t, Publish(ctx, linkEvent(t, org, "a")))
	assert.Equal(t, 0, countRows(t, `SELECT count(*) FROM notify.outbox`), "no subscription: nothing is stored")

	subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: "https://example.com/h"}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "b")))
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox`))

	// another type, another org: nothing
	other, err := NewEvent(TypeLinkDeleted, org, "/shorturls/b", LinkData{})
	require.NoError(t, err)
	require.NoError(t, Publish(ctx, other))
	require.NoError(t, Publish(ctx, linkEvent(t, uuid.Must(uuid.NewV4()), "c")))
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox`))

	// invalid events are refused
	bad := linkEvent(t, org, "d")
	bad.Type = "nope"
	assert.Error(t, Publish(ctx, bad))
}

func TestPublishTxIsAtomic(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: "https://example.com/h"}})

	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()

	// rolled back: no event
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, PublishTx(ctx, tx, linkEvent(t, org, "rolled")))
	require.NoError(t, tx.Rollback(ctx))
	assert.Equal(t, 0, countRows(t, `SELECT count(*) FROM notify.outbox`))

	// committed: the event
	tx, err = conn.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, PublishTx(ctx, tx, linkEvent(t, org, "committed")))
	require.NoError(t, tx.Commit(ctx))
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox WHERE payload->'data'->'link'->>'key' = 'committed'`))
}

func TestDedupeKey(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkLimitReached}, Preset: PresetGeneric, Target: Target{URL: "https://example.com/h"}})
	for i := 0; i < 3; i++ {
		e, err := NewEvent(TypeLinkLimitReached, org, "/shorturls/k", LimitData{Link: Link{Key: "k"}, Period: "day", Bucket: "2026-12-20"})
		require.NoError(t, err)
		require.NoError(t, Publish(ctx, e, WithDedupeKey("limit:k:day:2026-12-20")))
	}
	assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox`))
}

func TestGenericWebhookSignedDelivery(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "hook", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric,
		Target: Target{URL: rcv.URL + "/hook?token=abc", Headers: map[string]string{"X-Api-Key": "k1"}}})
	require.True(t, strings.HasPrefix(sub.Secret, "whsec_"))

	e := linkEvent(t, org, "signed")
	require.NoError(t, Publish(ctx, e))
	drain(t, newWorker(rcv, newClock(), nil))

	reqs := rcv.requests()
	require.Len(t, reqs, 1)
	r := reqs[0]
	assert.Equal(t, "POST", r.Method)
	assert.Equal(t, "k1", r.Header.Get("X-Api-Key"))
	assert.Equal(t, "abc", r.Query.Get("token"))
	assert.Equal(t, e.ID, r.Header.Get("Lnkby-Event"))
	assert.Equal(t, TypeLinkCreated, r.Header.Get("Lnkby-Event-Type"))
	assert.True(t, send.Verify(sub.Secret, r.Header.Get("Lnkby-Signature"), r.Body, time.Now(), 5*time.Minute), "signature verifies with the secret shown at creation")
	var got Event
	require.NoError(t, json.Unmarshal(r.Body, &got))
	assert.Equal(t, e.ID, got.ID)
	assert.Equal(t, SpecVersion, got.SpecVersion)
	assert.JSONEq(t, string(e.Data), string(got.Data))

	ds := deliveriesOf(t, org, sub.ID)
	require.Len(t, ds, 1)
	assert.Equal(t, "succeeded", ds[0].Status)
	assert.Equal(t, 1, ds[0].Attempts)
	assert.Equal(t, 200, *ds[0].LastStatusCode)
	assert.Equal(t, `{"ok":true}`, ds[0].ResponseExcerpt)
	assert.Equal(t, r.Header.Get("Lnkby-Delivery"), ds[0].ID)

	// rotating the secret changes the signature
	secret, err := RotateSecret(ctx, org, uuid.FromStringOrNil(sub.ID))
	require.NoError(t, err)
	assert.NotEqual(t, sub.Secret, secret)
	require.NoError(t, Publish(ctx, linkEvent(t, org, "rotated")))
	drain(t, newWorker(rcv, newClock(), nil))
	reqs = rcv.requests()
	require.Len(t, reqs, 2)
	assert.True(t, send.Verify(secret, reqs[1].Header.Get("Lnkby-Signature"), reqs[1].Body, time.Now(), time.Minute))
	assert.False(t, send.Verify(sub.Secret, reqs[1].Header.Get("Lnkby-Signature"), reqs[1].Body, time.Now(), time.Minute))
}

func TestFilterSelectsEvents(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "only vip", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric,
		Filter: `data.link.key.startsWith("vip")`, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "vip-1")))
	require.NoError(t, Publish(ctx, linkEvent(t, org, "plain")))
	drain(t, newWorker(rcv, newClock(), nil))
	require.Len(t, rcv.requests(), 1)
	assert.Contains(t, string(rcv.requests()[0].Body), "vip-1")
	assert.Len(t, deliveriesOf(t, org, sub.ID), 1)
}

// TestTwoWorkersSkipLocked: two workers sending at once deliver every delivery exactly once.
func TestTwoWorkersSkipLocked(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	const n = 40
	for i := 0; i < n; i++ {
		require.NoError(t, Publish(ctx, linkEvent(t, org, "k"+uuid.Must(uuid.NewV4()).String()[:8])))
	}
	c := newClock()
	w1 := newWorker(rcv, c, func(cfg *worker.Config) { cfg.Concurrency = 2 })
	w2 := newWorker(rcv, c, func(cfg *worker.Config) { cfg.Concurrency = 2 })
	var wg sync.WaitGroup
	for _, w := range []*worker.Worker{w1, w2} {
		wg.Add(1)
		go func(w *worker.Worker) {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if _, err := w.RunOnce(ctx); err != nil {
					t.Error(err)
				}
			}
		}(w)
	}
	wg.Wait()
	seen := map[string]int{}
	for _, r := range rcv.requests() {
		seen[r.Header.Get("Lnkby-Delivery")]++
	}
	assert.Len(t, seen, n, "every delivery sent")
	for id, k := range seen {
		assert.Equal(t, 1, k, "delivery %s sent once", id)
	}
	assert.Equal(t, n, countRows(t, `SELECT count(*) FROM notify.delivery WHERE subscription_id = $1 AND status = 'succeeded'`, uuid.FromStringOrNil(sub.ID)))
}

func TestRetriesWithBackoffThenFail(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	rcv.status.Store(500)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "r")))
	c := newClock()
	w := newWorker(rcv, c, nil)
	drain(t, w)

	d := deliveriesOf(t, org, sub.ID)[0]
	assert.Equal(t, "pending", d.Status)
	assert.Equal(t, 1, d.Attempts)
	assert.WithinDuration(t, c.Now().Add(time.Minute), *d.NextAttemptAt, time.Second, "first retry after 1m")

	// not due yet: nothing is sent
	c.Add(30 * time.Second)
	drain(t, w)
	assert.Len(t, rcv.requests(), 1)

	for i, wait := range worker.DefaultBackoff {
		c.Add(wait)
		drain(t, w)
		d = deliveriesOf(t, org, sub.ID)[0]
		assert.Equal(t, i+2, d.Attempts)
	}
	assert.Equal(t, "failed", d.Status)
	assert.Contains(t, d.LastError, "gave up after 7 attempts")
	assert.Len(t, rcv.requests(), 7)

	// manual retry: pending again, sent at once, succeeds
	rcv.status.Store(200)
	_, err := RetryDelivery(ctx, org, uuid.FromStringOrNil(d.ID))
	require.NoError(t, err)
	w2 := newWorker(rcv, &clock{t: time.Now()}, nil)
	drain(t, w2)
	d = deliveriesOf(t, org, sub.ID)[0]
	assert.Equal(t, "succeeded", d.Status)
}

func TestPermanentFailureAndRetryAfter(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	c := newClock()
	w := newWorker(rcv, c, nil)

	rcv.status.Store(404)
	require.NoError(t, Publish(ctx, linkEvent(t, org, "gone")))
	drain(t, w)
	d := deliveriesOf(t, org, sub.ID)[0]
	assert.Equal(t, "failed", d.Status, "a 4xx is not retried")
	assert.Equal(t, 1, d.Attempts)
	assert.Equal(t, "HTTP 404", d.LastError)

	rcv.status.Store(429)
	rcv.retryAfter.Store("300")
	require.NoError(t, Publish(ctx, linkEvent(t, org, "slow")))
	drain(t, w)
	d = deliveriesOf(t, org, sub.ID)[0]
	assert.Equal(t, "pending", d.Status, "429 is retried")
	assert.WithinDuration(t, c.Now().Add(300*time.Second), *d.NextAttemptAt, time.Second, "after Retry-After, not the 1m backoff")
}

func TestAutoDisable(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	rcv.status.Store(500)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	c := newClock()
	w := newWorker(rcv, c, func(cfg *worker.Config) { cfg.DisableAfter, cfg.DisableMinFailures = 3*time.Hour, 3 })

	for i := 0; i < 4; i++ {
		require.NoError(t, Publish(ctx, linkEvent(t, org, "f"+string(rune('a'+i)))))
		drain(t, w)
		c.Add(2 * time.Hour)
	}
	got, err := GetSubscription(ctx, org, uuid.FromStringOrNil(sub.ID))
	require.NoError(t, err)
	assert.False(t, got.Enabled, "failing for over 3h with 3+ failures: disabled")
	assert.Equal(t, "disabled", got.Status)
	assert.Contains(t, got.DisabledReason, "Disabled automatically")
	assert.Zero(t, countRows(t, `SELECT count(*) FROM notify.delivery WHERE subscription_id = $1 AND status = 'pending'`, uuid.FromStringOrNil(sub.ID)), "its pending deliveries are cancelled")

	// re-enabling clears the streak
	in := SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: got.Target.URL}}
	got, err = UpdateSubscription(ctx, org, uuid.FromStringOrNil(sub.ID), in)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Zero(t, got.ConsecutiveFailures)
	assert.Empty(t, got.DisabledReason)

	// a success ends a failing streak
	rcv.status.Store(200)
	require.NoError(t, Publish(ctx, linkEvent(t, org, "ok")))
	drain(t, w)
	got, _ = GetSubscription(ctx, org, uuid.FromStringOrNil(sub.ID))
	assert.Equal(t, "active", got.Status)
}

func clickEvent(t *testing.T, org uuid.UUID, key, country string) Event {
	t.Helper()
	e, err := NewEvent(TypeLinkClicked, org, "/shorturls/"+key, Click{Key: key, Time: time.Now().UTC(), Country: country, Device: "mobile"})
	require.NoError(t, err)
	return e
}

func TestClickBatching(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	all := subscribe(t, org, SubscriptionInput{Name: "all", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric, Target: Target{URL: rcv.URL + "/all"}})
	us := subscribe(t, org, SubscriptionInput{Name: "us", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric, Filter: `data.country == "US"`, Target: Target{URL: rcv.URL + "/us"}})

	// clicks are written with the counters' batch: PublishStmt in BulkExec
	var stmts []shareddb.Stmt
	for _, cc := range []string{"US", "DE", "US"} {
		st, err := PublishStmt(clickEvent(t, org, "k", cc))
		require.NoError(t, err)
		stmts = append(stmts, st)
	}
	require.NoError(t, shareddb.BulkExec(ctx, stmts))
	assert.Equal(t, 3, countRows(t, `SELECT count(*) FROM notify.outbox WHERE type = 'link.clicked'`))

	c := newClock()
	w := newWorker(rcv, c, nil)
	drain(t, w)
	assert.Empty(t, rcv.requests(), "clicks wait for the batch window")

	c.Add(61 * time.Second)
	drain(t, w)
	reqs := rcv.requests()
	require.Len(t, reqs, 2, "one delivery per subscription")
	counts := map[string]int{}
	for _, r := range reqs {
		var e struct {
			Type string     `json:"type"`
			Data ClickBatch `json:"data"`
		}
		require.NoError(t, json.Unmarshal(r.Body, &e))
		assert.Equal(t, TypeLinkClicked, e.Type)
		assert.Equal(t, len(e.Data.Clicks), e.Data.Count)
		counts[r.Header.Get("Lnkby-Delivery")] = e.Data.Count
	}
	assert.Equal(t, 3, deliveriesOf(t, org, all.ID)[0].EventCount)
	assert.Equal(t, 2, deliveriesOf(t, org, us.ID)[0].EventCount, "the filter applies per click")
	assert.Zero(t, countRows(t, `SELECT count(*) FROM notify.outbox`))
}

func TestClickBatchSizeCap(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "all", EventTypes: []string{TypeLinkClicked}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	var stmts []shareddb.Stmt
	for i := 0; i < 25; i++ {
		st, err := PublishStmt(clickEvent(t, org, "k", "US"))
		require.NoError(t, err)
		stmts = append(stmts, st)
	}
	require.NoError(t, shareddb.BulkExec(ctx, stmts))
	// a full batch goes at once, without waiting for the window
	w := newWorker(rcv, newClock(), func(cfg *worker.Config) { cfg.ClickBatch = 10 })
	drain(t, w)
	ds := deliveriesOf(t, org, sub.ID)
	require.Len(t, ds, 2, "two full batches of 10; the last 5 wait")
	assert.Equal(t, 10, ds[0].EventCount)
	assert.Equal(t, 5, countRows(t, `SELECT count(*) FROM notify.outbox`))
}

func TestFormRelayDelivery(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	e, err := NewEvent(TypeFormSubmitted, org, "/landingpages/p", FormData{Page: Page{ID: "p", Name: "Contact"},
		Submission: Submission{ID: "s1", Fields: FieldsOf(map[string][]string{"name": {"Grace"}, "fruit": {"apple", "pear"}})}})
	require.NoError(t, err)
	// no subscription at all, but the page's own relay: the event is kept and relayed
	require.NoError(t, Publish(ctx, e, WithFormRelay(rcv.URL+"/form", "POST", "Authorization: Bearer t0k")))
	drain(t, newWorker(rcv, newClock(), nil))
	reqs := rcv.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "Bearer t0k", reqs[0].Header.Get("Authorization"))
	assert.Equal(t, "application/x-www-form-urlencoded", reqs[0].Header.Get("Content-Type"))
	vals, _ := url.ParseQuery(string(reqs[0].Body))
	assert.Equal(t, "Grace", vals.Get("name"))
	assert.Equal(t, []string{"apple", "pear"}, vals["fruit"])

	st, err := RelayStatus(ctx, org, []uuid.UUID{uuid.FromStringOrNil(e.ID)})
	require.NoError(t, err)
	assert.Equal(t, "succeeded", st[e.ID].Status)
}

func TestManageMasksSecrets(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	slack := subscribe(t, org, SubscriptionInput{Name: "Slack", EventTypes: []string{TypeFormSubmitted}, Preset: PresetSlack,
		Target: Target{URL: "https://hooks.slack.com/services/T000/B000/XXXXsecretXXXX"}})
	assert.Equal(t, "https://hooks.slack.com/…XXXX", slack.Target.URL)
	tg := subscribe(t, org, SubscriptionInput{Name: "TG", EventTypes: []string{TypeFormSubmitted}, Preset: PresetTelegram,
		Target: Target{BotToken: "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", ChatID: "-100123"}})
	assert.Equal(t, "123456789:"+Masked, tg.Target.BotToken)
	assert.Equal(t, "-100123", tg.Target.ChatID)
	gen := subscribe(t, org, SubscriptionInput{Name: "Gen", EventTypes: []string{TypeFormSubmitted}, Preset: PresetGeneric,
		Target: Target{URL: "https://example.com/h?token=zzz", Headers: map[string]string{"Authorization": "Bearer sss"}}})
	assert.Equal(t, "https://example.com/h?token="+Masked, gen.Target.URL)
	assert.Equal(t, Masked, gen.Target.Headers["Authorization"])

	list, err := ListSubscriptions(ctx, org)
	require.NoError(t, err)
	raw, _ := json.Marshal(list)
	for _, secret := range []string{"XXXXsecretXXXX", "AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", "zzz", "Bearer sss", "whsec_"} {
		assert.NotContains(t, string(raw), secret)
	}

	// sending the masked view back keeps the stored secrets
	upd, err := UpdateSubscription(ctx, org, uuid.FromStringOrNil(gen.ID), SubscriptionInput{Name: "Gen 2", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: gen.Target})
	require.NoError(t, err)
	assert.Equal(t, "Gen 2", upd.Name)
	stored, err := store.GetSubscription(ctx, &org, uuid.FromStringOrNil(gen.ID))
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/h?token=zzz", stored.Target.URL)
	assert.Equal(t, "Bearer sss", stored.Target.Headers["Authorization"])

	_, err = UpdateSubscription(ctx, org, uuid.FromStringOrNil(tg.ID), SubscriptionInput{Name: "TG", EventTypes: []string{TypeFormSubmitted}, Preset: PresetTelegram, Target: Target{BotToken: tg.Target.BotToken, ChatID: "@chan_name"}})
	require.NoError(t, err)
	stored, _ = store.GetSubscription(ctx, &org, uuid.FromStringOrNil(tg.ID))
	assert.Equal(t, "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", stored.Target.BotToken)
	assert.Equal(t, "@chan_name", stored.Target.ChatID)

	// another org can't see or change it
	_, err = GetSubscription(ctx, uuid.Must(uuid.NewV4()), uuid.FromStringOrNil(gen.ID))
	assert.True(t, errors.Is(err, service.ErrNotFound))
}

func TestManageValidation(t *testing.T) {
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	for name, in := range map[string]SubscriptionInput{
		"no name":      {EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: "https://e.com"}},
		"no events":    {Name: "x", Preset: PresetGeneric, Target: Target{URL: "https://e.com"}},
		"bad event":    {Name: "x", EventTypes: []string{"link.exploded"}, Preset: PresetGeneric, Target: Target{URL: "https://e.com"}},
		"bad preset":   {Name: "x", EventTypes: []string{TypeLinkCreated}, Preset: "whatsapp", Target: Target{URL: "https://e.com"}},
		"bad filter":   {Name: "x", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Filter: "data ==", Target: Target{URL: "https://e.com"}},
		"bad jq":       {Name: "x", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Transform: "{", Target: Target{URL: "https://e.com"}},
		"bad target":   {Name: "x", EventTypes: []string{TypeLinkCreated}, Preset: PresetSlack, Target: Target{URL: "http://insecure"}},
		"bad telegram": {Name: "x", EventTypes: []string{TypeLinkCreated}, Preset: PresetTelegram, Target: Target{BotToken: "x"}},
	} {
		_, err := CreateSubscription(ctx, org, nil, in)
		assert.ErrorIs(t, err, service.ErrValidation, name)
	}
}

func TestSendTestAndPreview(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "Sales team", EventTypes: []string{TypeFormSubmitted}, Preset: PresetSlack, Target: Target{URL: strings.Replace(rcv.URL, "http://", "https://", 1)}})
	// Slack needs https; point the stored URL at the plain receiver for the test
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `UPDATE notify.subscription SET target = jsonb_build_object('url', $2::text) WHERE id = $1`, uuid.FromStringOrNil(sub.ID), rcv.URL+"/slack")
	conn.Release()
	require.NoError(t, err)

	d, err := SendTest(ctx, org, uuid.FromStringOrNil(sub.ID))
	require.NoError(t, err)
	assert.Equal(t, "succeeded", d.Status)
	assert.Equal(t, TypeTest, d.EventType)
	reqs := rcv.requests()
	require.Len(t, reqs, 1)
	assert.Contains(t, string(reqs[0].Body), "Test notification from lnk.by")
	assert.Contains(t, string(reqs[0].Body), "Sales team")

	// a failing test is tried once and not retried
	rcv.status.Store(503)
	d, err = SendTest(ctx, org, uuid.FromStringOrNil(sub.ID))
	require.NoError(t, err)
	assert.Equal(t, "failed", d.Status)
	assert.Equal(t, 1, d.Attempts)

	p, err := Preview(ctx, PreviewInput{EventType: TypeFormSubmitted, Preset: PresetTelegram, Target: Target{ChatID: "-1"}})
	require.NoError(t, err)
	assert.True(t, p.Matches)
	assert.Contains(t, string(p.Output), "Ada &lt;Lovelace&gt;")
	assert.Equal(t, "https://api.telegram.org/…", p.URL)

	p, err = Preview(ctx, PreviewInput{EventType: TypeFormSubmitted, Preset: PresetGeneric, Transform: `{page: .data.page.name}`, Filter: `data.page.name == "Other"`,
		Target: Target{URL: "https://e.com/x", Headers: map[string]string{"Authorization": "secret"}}})
	require.NoError(t, err)
	assert.False(t, p.Matches)
	assert.JSONEq(t, `{"page":"Contact us"}`, string(p.Output))
	assert.Equal(t, Masked, p.Headers["Authorization"])
	assert.Equal(t, Masked, p.Headers["Lnkby-Signature"])

	p, err = Preview(ctx, PreviewInput{EventType: TypeFormSubmitted, Preset: PresetGeneric, Transform: `error("nope")`})
	require.NoError(t, err)
	assert.Contains(t, p.Error, "nope")

	// a click filter sees one click, as in the worker
	p, err = Preview(ctx, PreviewInput{EventType: TypeLinkClicked, Preset: PresetSlack, Filter: `data.country == "DE" && data.qr == "flyer"`})
	require.NoError(t, err)
	assert.Empty(t, p.Error)
	assert.True(t, p.Matches)
}

func TestDisabledSubscriptionCancelsDeliveries(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "x")))
	w := newWorker(rcv, newClock(), nil)
	_, err := w.DispatchEvents(ctx)
	require.NoError(t, err)
	off := false
	_, err = UpdateSubscription(ctx, org, uuid.FromStringOrNil(sub.ID), SubscriptionInput{Name: "s", Enabled: &off, EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	require.NoError(t, err)
	drain(t, w)
	assert.Empty(t, rcv.requests())
	assert.Equal(t, "cancelled", deliveriesOf(t, org, sub.ID)[0].Status)
}

func TestDeleteOrg(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: "https://e.com"}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "x")))
	require.NoError(t, DeleteOrg(ctx, org))
	n, err := CountSubscriptions(ctx, org)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Zero(t, countRows(t, `SELECT count(*) FROM notify.outbox WHERE org_id = $1`, org))
}
