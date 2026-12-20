package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		// let the drain reach the httptest receiver on 127.0.0.1
		_ = os.Setenv("NOTIFY_ALLOW_PRIVATE_TARGETS", "true")
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

func notifyDrainReceiver(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func notifyDrainPublish(t *testing.T, org uuid.UUID, keys ...string) {
	t.Helper()
	for _, k := range keys {
		e, err := notify.NewEvent(notify.TypeLinkCreated, org, "/shorturls/"+k, notify.LinkData{Link: notify.Link{Key: k, ShortURL: "https://lnk.by/" + k, Target: "https://example.com/" + k}})
		if err != nil {
			t.Fatal(err)
		}
		if err := notify.Publish(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
}

func notifyDrainSubscribe(t *testing.T, org uuid.UUID, url string) uuid.UUID {
	t.Helper()
	s, err := notify.CreateSubscription(context.Background(), org, nil, notify.SubscriptionInput{
		Name: "drain", EventTypes: []string{notify.TypeLinkCreated}, Preset: notify.PresetGeneric, Target: notify.Target{URL: url},
	})
	if err != nil {
		t.Fatal(err)
	}
	return uuid.FromStringOrNil(s.ID)
}

func notifyDrainStatuses(t *testing.T, org, sub uuid.UUID) map[string]int {
	t.Helper()
	ds, err := notify.ListDeliveries(context.Background(), org, sub, "", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]int{}
	for _, d := range ds {
		m[d.Status]++
	}
	return m
}

// The lambda (no deadline in a plain context) works the outbox until nothing is due.
func TestDrainDeliversEverythingDue(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	srv, hits := notifyDrainReceiver(t)
	sub := notifyDrainSubscribe(t, org, srv.URL)
	notifyDrainPublish(t, org, "a", "b", "c")

	if err := drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("receiver got %d requests, want 3", got)
	}
	if st := notifyDrainStatuses(t, org, sub); st["succeeded"] != 3 || len(st) != 1 {
		t.Fatalf("delivery statuses %v, want 3 succeeded", st)
	}

	// nothing left: a second run is a no-op
	if err := drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 3 {
		t.Fatalf("receiver got %d requests after an empty drain, want 3", got)
	}
}

// With the lambda's deadline far enough away, the drain runs and finishes well before it.
func TestDrainWithDeadline(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	srv, hits := notifyDrainReceiver(t)
	notifyDrainSubscribe(t, org, srv.URL)
	notifyDrainPublish(t, org, "d")

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	start := time.Now()
	if err := drain(ctx); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("receiver got %d requests, want 1", got)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatal("the drain ran into the reserve kept before the lambda's deadline")
	}
}

// A deadline that leaves no time after the reserve: the drain stops at once and does not touch the
// outbox, so the next scheduled run picks the work up.
func TestDrainKeepsReserveBeforeDeadline(t *testing.T) {
	org := uuid.Must(uuid.NewV4())
	srv, hits := notifyDrainReceiver(t)
	sub := notifyDrainSubscribe(t, org, srv.URL)
	notifyDrainPublish(t, org, "e")

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if err := drain(ctx); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("receiver got %d requests past the deadline, want 0", got)
	}
	if st := notifyDrainStatuses(t, org, sub); len(st) != 0 {
		t.Fatalf("deliveries %v created past the deadline, want none", st)
	}

	// the next run delivers it
	if err := drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("receiver got %d requests, want 1", got)
	}
}
