package notify

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/notify/internal/worker"
)

func TestModeFromEnv(t *testing.T) {
	for v, want := range map[string]WorkerMode{"": WorkerInProc, "inproc": WorkerInProc, " InProc ": WorkerInProc, "off": WorkerOff, " OFF\n": WorkerOff} {
		t.Setenv("NOTIFY_WORKER", v)
		m, err := ModeFromEnv()
		require.NoError(t, err, "%q", v)
		assert.Equal(t, want, m, "%q", v)
	}
	t.Setenv("NOTIFY_WORKER", "lambda")
	_, err := ModeFromEnv()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"lambda"`)
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("NOTIFY_POLL_INTERVAL", " 250ms ")
	t.Setenv("NOTIFY_CLICK_BATCH_WINDOW", "soon")
	t.Setenv("NOTIFY_CONCURRENCY", "7")
	t.Setenv("NOTIFY_ALLOW_PRIVATE_TARGETS", "false")
	cfg := configFromEnv()
	assert.Equal(t, 250*time.Millisecond, cfg.Poll)
	assert.Zero(t, cfg.ClickWindow, "an invalid duration falls back to the default")
	assert.Equal(t, 7, cfg.Concurrency)
	assert.Nil(t, cfg.Client, "private targets off: the worker builds its SSRF-guarded client")

	// the defaults are what the worker then fills in
	w := worker.New(cfg).Config()
	assert.Equal(t, time.Minute, w.ClickWindow)
	require.NotNil(t, w.Client)

	t.Setenv("NOTIFY_CLICK_BATCH_WINDOW", "-5s")
	t.Setenv("NOTIFY_CONCURRENCY", "0")
	t.Setenv("NOTIFY_ALLOW_PRIVATE_TARGETS", "1")
	cfg = configFromEnv()
	assert.Zero(t, cfg.ClickWindow, "a negative duration is ignored")
	assert.Zero(t, cfg.Concurrency)
	assert.NotNil(t, cfg.Client, "private targets allowed: a plain client")

	t.Setenv("NOTIFY_POLL_INTERVAL", "")
	assert.Zero(t, configFromEnv().Poll)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// returnsWithin fails unless f returns within d.
func returnsWithin(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s did not return within %s", what, d)
	}
}

// TestWorkerRunLoop: Run picks up events published while it idles, retries a failing delivery on its
// backoff, and returns once its context is cancelled.
func TestWorkerRunLoop(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	rcv.status.Store(503)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	w := worker.New(worker.Config{Client: rcv.Client(), Poll: 20 * time.Millisecond, Backoff: []time.Duration{300 * time.Millisecond, 300 * time.Millisecond}})

	runCtx, cancel := context.WithCancel(ctx)
	var stopped atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(runCtx)
		stopped.Store(true)
	}()
	defer func() { cancel(); <-done }()

	time.Sleep(60 * time.Millisecond) // a few idle rounds first
	assert.Empty(t, rcv.requests())
	require.NoError(t, Publish(ctx, linkEvent(t, org, "loop")))

	waitFor(t, "the first attempt", func() bool { return len(rcv.requests()) >= 1 })
	rcv.status.Store(200)
	waitFor(t, "the retry to succeed", func() bool {
		ds := deliveriesOf(t, org, sub.ID)
		return len(ds) == 1 && ds[0].Status == "succeeded"
	})
	ds := deliveriesOf(t, org, sub.ID)
	assert.Equal(t, 2, ds[0].Attempts, "failed once, then delivered on the retry")
	reqs := rcv.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, reqs[0].Header.Get("Lnkby-Delivery"), reqs[1].Header.Get("Lnkby-Delivery"), "the same delivery is retried")

	assert.False(t, stopped.Load())
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
	assert.True(t, stopped.Load())

	// nothing is sent once it stopped
	require.NoError(t, Publish(ctx, linkEvent(t, org, "after")))
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, rcv.requests(), 2)
}

// TestWorkerRunGivesUp: with a short backoff schedule the loop retries until the schedule is used up,
// then fails the delivery for good.
func TestWorkerRunGivesUp(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	rcv.status.Store(500)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	require.NoError(t, Publish(ctx, linkEvent(t, org, "fail")))
	w := worker.New(worker.Config{Client: rcv.Client(), Poll: 10 * time.Millisecond, Backoff: []time.Duration{20 * time.Millisecond, 20 * time.Millisecond}})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); w.Run(runCtx) }()
	defer func() { cancel(); <-done }()

	waitFor(t, "the delivery to fail", func() bool {
		ds := deliveriesOf(t, org, sub.ID)
		return len(ds) == 1 && ds[0].Status == "failed"
	})
	d := deliveriesOf(t, org, sub.ID)[0]
	assert.Equal(t, 3, d.Attempts, "one attempt plus one per backoff step")
	assert.Contains(t, d.LastError, "gave up after 3 attempts")
	assert.Len(t, rcv.requests(), 3)
}

func TestStartInProc(t *testing.T) {
	t.Run("bad mode", func(t *testing.T) {
		t.Setenv("NOTIFY_WORKER", "sometimes")
		stop, err := StartInProc()
		assert.Error(t, err)
		assert.Nil(t, stop)
	})

	t.Run("off", func(t *testing.T) {
		clean(t)
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		rcv := newReceiver(t)
		subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
		require.NoError(t, Publish(ctx, linkEvent(t, org, "off")))
		t.Setenv("NOTIFY_WORKER", "off")
		stop, err := StartInProc()
		require.NoError(t, err)
		time.Sleep(150 * time.Millisecond)
		returnsWithin(t, time.Second, "stop", stop)
		assert.Empty(t, rcv.requests(), "no worker runs in this process")
		assert.Equal(t, 1, countRows(t, `SELECT count(*) FROM notify.outbox`), "the event waits for an external worker")
	})

	t.Run("inproc", func(t *testing.T) {
		clean(t)
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		rcv := newReceiver(t)
		sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
		require.NoError(t, Publish(ctx, linkEvent(t, org, "inproc")))
		t.Setenv("NOTIFY_WORKER", "")
		stop, err := StartInProc()
		require.NoError(t, err)
		stopped := false
		defer func() {
			if !stopped {
				stop()
			}
		}()
		waitFor(t, "the in-process worker to deliver", func() bool {
			ds := deliveriesOf(t, org, sub.ID)
			return len(ds) == 1 && ds[0].Status == "succeeded"
		})
		require.Len(t, rcv.requests(), 1)
		// stop cancels the loop and waits for it (graceful shutdown), even while it idles on Poll
		returnsWithin(t, 5*time.Second, "stop", stop)
		stopped = true
	})
}

func TestDrainOnce(t *testing.T) {
	clean(t)
	ctx := context.Background()
	org := uuid.Must(uuid.NewV4())
	rcv := newReceiver(t)
	sub := subscribe(t, org, SubscriptionInput{Name: "s", EventTypes: []string{TypeLinkCreated}, Preset: PresetGeneric, Target: Target{URL: rcv.URL}})
	for _, k := range []string{"d1", "d2", "d3"} {
		require.NoError(t, Publish(ctx, linkEvent(t, org, k)))
	}
	n, err := DrainOnce(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, 6, "3 events dispatched and 3 deliveries sent")
	assert.Len(t, rcv.requests(), 3)
	for _, d := range deliveriesOf(t, org, sub.ID) {
		assert.Equal(t, "succeeded", d.Status)
	}

	// nothing left: one empty round
	n, err = DrainOnce(ctx)
	require.NoError(t, err)
	assert.Zero(t, n)

	// a context that has already ended does no work
	require.NoError(t, Publish(ctx, linkEvent(t, org, "late")))
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	n, err = DrainOnce(cctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	assert.Len(t, rcv.requests(), 3)
}
