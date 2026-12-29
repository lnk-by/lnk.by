// Package worker moves events from the outbox to their targets: it fans events out to matching
// subscriptions (CEL filter), batches clicks, and sends due deliveries (jq transform, HTTP) with retries.
// Several workers may run at once (in several processes): rows are claimed with FOR UPDATE SKIP LOCKED,
// and a delivery being sent is leased, so one that a crashed worker held is retried after the lease.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/netguard"
	"github.com/lnk.by/shared/service/notify/internal/filter"
	"github.com/lnk.by/shared/service/notify/internal/send"
	"github.com/lnk.by/shared/service/notify/internal/store"
	"github.com/lnk.by/shared/service/notify/internal/transform"
)

// DefaultBackoff is the wait before each retry: 7 attempts over about 21 hours, then the delivery fails.
var DefaultBackoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}

// Config tunes a worker; zero values take the defaults.
type Config struct {
	Client             *http.Client     // default: SSRF-guarded, RequestTimeout
	Now                func() time.Time // default: time.Now
	Poll               time.Duration    // idle wait between rounds (2s)
	ClickWindow        time.Duration    // clicks wait this long to be batched (60s)
	ClickBatch         int              // at most this many clicks per delivery (100)
	Concurrency        int              // parallel sends (4)
	Lease              time.Duration    // a claimed delivery is someone's for this long (2m)
	RequestTimeout     time.Duration    // per HTTP request (15s)
	Backoff            []time.Duration  // retry schedule (DefaultBackoff)
	MaxRetryAfter      time.Duration    // longest Retry-After honored (24h)
	DisableAfter       time.Duration    // a subscription failing this long … (72h)
	DisableMinFailures int              // … with at least this many failed attempts is disabled (10)
	Retention          time.Duration    // finished deliveries are kept this long (30 days)
	InboxRetention     time.Duration    // inbox items (and resolved alerts) are kept this long (90 days)
}

// Worker delivers notifications.
type Worker struct {
	cfg       Config
	lastPurge time.Time
}

// New returns a worker with cfg's defaults filled in.
func New(cfg Config) *Worker {
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 15 * time.Second
	}
	if cfg.Client == nil {
		cfg.Client = netguard.Client(cfg.RequestTimeout)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Poll <= 0 {
		cfg.Poll = 2 * time.Second
	}
	if cfg.ClickWindow <= 0 {
		cfg.ClickWindow = time.Minute
	}
	if cfg.ClickBatch <= 0 {
		cfg.ClickBatch = 100
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 4
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 2 * time.Minute
	}
	if cfg.Backoff == nil {
		cfg.Backoff = DefaultBackoff
	}
	if cfg.MaxRetryAfter <= 0 {
		cfg.MaxRetryAfter = 24 * time.Hour
	}
	if cfg.DisableAfter <= 0 {
		cfg.DisableAfter = 72 * time.Hour
	}
	if cfg.DisableMinFailures <= 0 {
		cfg.DisableMinFailures = 10
	}
	if cfg.Retention <= 0 {
		cfg.Retention = 30 * 24 * time.Hour
	}
	if cfg.InboxRetention <= 0 {
		cfg.InboxRetention = 90 * 24 * time.Hour
	}
	return &Worker{cfg: cfg}
}

// Config returns the effective configuration.
func (w *Worker) Config() Config { return w.cfg }

// Run works until ctx is cancelled, then returns after the round in progress (whose sends finish on
// their own timeouts).
func (w *Worker) Run(ctx context.Context) {
	slog.Info("notification worker started", "poll", w.cfg.Poll, "clickWindow", w.cfg.ClickWindow)
	for {
		n, err := w.RunOnce(context.WithoutCancel(ctx))
		if err != nil {
			slog.Warn("notification worker round failed", "error", err)
		}
		wait := w.cfg.Poll
		if n > 0 && err == nil {
			wait = 0 // more may be waiting
		}
		select {
		case <-ctx.Done():
			slog.Info("notification worker stopped")
			return
		case <-time.After(wait):
		}
	}
}

// RunOnce does one round: dispatch events, batch due clicks, send due deliveries, purge the old log.
// It returns how many items it handled.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	var errs []error
	n1, err := w.DispatchEvents(ctx)
	errs = append(errs, err)
	n2, err := w.BatchClicks(ctx)
	errs = append(errs, err)
	n3, err := w.DeliverDue(ctx)
	errs = append(errs, err)
	if now := w.cfg.Now(); now.Sub(w.lastPurge) > time.Hour {
		w.lastPurge = now
		if _, err := store.PurgeDeliveries(ctx, now.Add(-w.cfg.Retention)); err != nil {
			errs = append(errs, err)
		}
		if _, err := store.PurgeInbox(ctx, now.Add(-w.cfg.InboxRetention)); err != nil {
			errs = append(errs, err)
		}
	}
	return n1 + n2 + n3, errors.Join(errs...)
}

// DispatchEvents fans pending events out to matching subscriptions (and page relays) as deliveries, and
// puts system alerts into the organization's inbox (the built-in "inbox" delivery, docs/INBOX.md).
func (w *Worker) DispatchEvents(ctx context.Context) (int, error) {
	n := 0
	err := store.InTx(ctx, func(tx pgx.Tx) error {
		rows, err := store.ClaimEvents(ctx, tx, 100)
		if err != nil {
			return err
		}
		n = len(rows)
		now := w.cfg.Now()
		type key struct {
			org uuid.UUID
			typ string
		}
		subsOf := map[key][]store.Subscription{}
		for _, r := range rows {
			if r.Relay != nil {
				if err := store.InsertDelivery(ctx, tx, &store.Delivery{OrgID: r.OrgID, EventID: r.ID, EventType: r.Type, Payload: r.Payload, Relay: r.Relay, NextAttemptAt: now}); err != nil {
					return err
				}
			}
			if r.Type == store.InboxEventType {
				if err := deliverToInbox(ctx, tx, r); err != nil {
					return err
				}
			}
			k := key{r.OrgID, r.Type}
			subs, ok := subsOf[k]
			if !ok {
				if subs, err = store.MatchingSubscriptions(ctx, tx, r.OrgID, r.Type); err != nil {
					return err
				}
				subsOf[k] = subs
			}
			for _, s := range subs {
				d := &store.Delivery{OrgID: r.OrgID, SubscriptionID: &s.ID, EventID: r.ID, EventType: r.Type, Payload: r.Payload, NextAttemptAt: now}
				ok, ferr := filter.Match(ctx, s.Filter, r.Payload)
				switch {
				case ferr != nil:
					d.Status, d.LastError = store.StatusFailed, ferr.Error()
				case !ok:
					continue
				}
				if err := store.InsertDelivery(ctx, tx, d); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return n, err
}

// BatchClicks turns waiting clicks into one link.clicked delivery per subscription per batch: an
// organization's clicks wait ClickWindow from the oldest, or go at once when ClickBatch are waiting.
// A subscription's filter is applied to each click (as a single-click link.clicked event).
func (w *Worker) BatchClicks(ctx context.Context) (int, error) {
	now := w.cfg.Now()
	orgs, err := store.DueClickOrgs(ctx, now.Add(-w.cfg.ClickWindow), w.cfg.ClickBatch)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, org := range orgs {
		err := store.InTx(ctx, func(tx pgx.Tx) error {
			clicks, err := store.ClaimClicks(ctx, tx, org, w.cfg.ClickBatch)
			if err != nil || len(clicks) == 0 {
				return err
			}
			total += len(clicks)
			subs, err := store.MatchingSubscriptions(ctx, tx, org, "link.clicked")
			if err != nil {
				return err
			}
			for _, s := range subs {
				var matched []json.RawMessage
				var ferr error
				for _, c := range clicks {
					ok, err := filter.Match(ctx, s.Filter, c.Payload)
					if err != nil {
						ferr = err
						continue
					}
					if ok {
						var ev struct {
							Data json.RawMessage `json:"data"`
						}
						if json.Unmarshal(c.Payload, &ev) == nil {
							matched = append(matched, ev.Data)
						}
					}
				}
				if len(matched) == 0 && ferr == nil {
					continue
				}
				id := uuid.Must(uuid.NewV4())
				payload, err := json.Marshal(map[string]any{
					"id": id.String(), "type": "link.clicked", "specVersion": "1.0", "time": now.UTC().Truncate(time.Millisecond),
					"orgId": org.String(), "source": "/shorturls", "data": map[string]any{"count": len(matched), "clicks": nonNil(matched)},
				})
				if err != nil {
					return err
				}
				d := &store.Delivery{OrgID: org, SubscriptionID: &s.ID, EventID: id, EventType: "link.clicked", EventCount: len(matched), Payload: payload, NextAttemptAt: now}
				if len(matched) == 0 {
					d.Status, d.LastError, d.EventCount = store.StatusFailed, ferr.Error(), 0
				}
				if err := store.InsertDelivery(ctx, tx, d); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// alertEvent is the part of a system.alert envelope the inbox keeps (notify.AlertData).
type alertEvent struct {
	ID   uuid.UUID `json:"id"`
	Time time.Time `json:"time"`
	Data struct {
		AlertID  *uuid.UUID      `json:"alertId"`
		Key      string          `json:"key"`
		Severity string          `json:"severity"`
		Audience string          `json:"audience"`
		UserID   *uuid.UUID      `json:"userId"`
		Title    string          `json:"title"`
		Body     string          `json:"body"`
		Link     string          `json:"link"`
		Params   json.RawMessage `json:"params"`
	} `json:"data"`
}

// deliverToInbox stores a system.alert as an inbox item of its organization. A malformed event is
// logged and dropped (it can't become valid by retrying).
func deliverToInbox(ctx context.Context, tx pgx.Tx, r store.OutboxRow) error {
	var ev alertEvent
	err := json.Unmarshal(r.Payload, &ev)
	d := ev.Data
	validAudience := (d.Audience == "admins" || d.Audience == "members") && d.UserID == nil || (d.Audience == "user" || d.Audience == "user_admins") && d.UserID != nil
	validSeverity := d.Severity == "info" || d.Severity == "warning" || d.Severity == "problem"
	if err != nil || d.Title == "" || d.Key == "" || !validAudience || !validSeverity {
		slog.Warn("dropping a malformed system alert", "event", r.ID, "error", err)
		return nil
	}
	org := r.OrgID
	eventID := r.ID
	params := []byte(ev.Data.Params)
	if len(params) == 0 || string(params) == "null" {
		params = nil
	}
	return store.InsertInboxItem(ctx, tx, &store.InboxItem{
		OrgID: &org, Audience: ev.Data.Audience, UserID: ev.Data.UserID, Severity: ev.Data.Severity,
		Title: ev.Data.Title, Body: ev.Data.Body, Link: ev.Data.Link, Source: ev.Data.Key, Params: params,
		AlertID: ev.Data.AlertID, EventID: &eventID, CreatedAt: ev.Time,
	})
}

func nonNil(v []json.RawMessage) []json.RawMessage {
	if v == nil {
		return []json.RawMessage{}
	}
	return v
}

// DeliverDue sends the deliveries that are due, Concurrency at a time.
func (w *Worker) DeliverDue(ctx context.Context) (int, error) {
	ds, err := store.ClaimDue(ctx, w.cfg.Now(), w.cfg.Lease, w.cfg.Concurrency*4)
	if err != nil || len(ds) == 0 {
		return 0, err
	}
	sem := make(chan struct{}, w.cfg.Concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for _, d := range ds {
		sem <- struct{}{}
		wg.Add(1)
		go func(d store.Delivery) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := w.Attempt(ctx, d); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(d)
	}
	wg.Wait()
	return len(ds), errors.Join(errs...)
}

// TestEventType is tried once, never retried, and does not count toward auto-disable.
const TestEventType = "notification.test"

// Attempt makes one delivery attempt and records it. It returns the recorded outcome.
func (w *Worker) Attempt(ctx context.Context, d store.Delivery) (store.Attempt, error) {
	now := w.cfg.Now()
	a := store.Attempt{Attempts: d.Attempts + 1}
	var sub *store.Subscription
	req, prepErr := func() (*send.Request, error) {
		if d.SubscriptionID == nil {
			if d.Relay == nil {
				return nil, errors.New("delivery has no target")
			}
			var ev struct {
				Data struct {
					Submission struct {
						Fields map[string]any `json:"fields"`
					} `json:"submission"`
				} `json:"data"`
			}
			if err := json.Unmarshal(d.Payload, &ev); err != nil {
				return nil, fmt.Errorf("bad event: %w", err)
			}
			return send.BuildRelay(*d.Relay, ev.Data.Submission.Fields)
		}
		var err error
		if sub, err = store.GetSubscription(ctx, nil, *d.SubscriptionID); err != nil {
			return nil, err
		}
		if !sub.Enabled && d.EventType != TestEventType {
			return nil, errCancelled
		}
		body, err := transform.Run(ctx, TransformOf(sub.Preset, sub.Transform), d.Payload, VarsOf(sub))
		if err != nil {
			return nil, err
		}
		return send.Build(sub.Preset, sub.Target, body, send.Meta{EventID: d.EventID.String(), EventType: d.EventType, DeliveryID: d.ID.String(), Secret: sub.Secret}, now)
	}()
	switch {
	case errors.Is(prepErr, store.ErrNotFound):
		return a, nil // the subscription was deleted (its deliveries go with it)
	case errors.Is(prepErr, errCancelled):
		a.Status, a.Attempts, a.Error, a.Next = store.StatusCancelled, d.Attempts, "the subscription is disabled", now
		return a, store.RecordAttempt(ctx, d.ID, a)
	case prepErr != nil:
		a.Status, a.Error, a.Next = store.StatusFailed, prepErr.Error(), now
		return a, w.finish(ctx, d, sub, a, now)
	}

	sendCtx, cancel := context.WithTimeout(ctx, w.cfg.RequestTimeout)
	res := send.Do(sendCtx, w.cfg.Client, req, w.cfg.Now)
	cancel()
	a.StatusCode, a.Error, a.Excerpt, a.Duration = res.StatusCode, res.Error, res.Excerpt, res.Duration
	switch res.Outcome {
	case send.Success:
		a.Status, a.Next = store.StatusSucceeded, now
		a.Delivered = &now
	case send.Retry:
		if d.EventType == TestEventType || a.Attempts > len(w.cfg.Backoff) {
			a.Status, a.Next = store.StatusFailed, now
			if d.EventType != TestEventType {
				a.Error = fmt.Sprintf("gave up after %d attempts: %s", a.Attempts, a.Error)
			}
		} else {
			wait := w.cfg.Backoff[a.Attempts-1]
			if res.RetryAfter > 0 {
				wait = min(res.RetryAfter, w.cfg.MaxRetryAfter)
			}
			a.Status, a.Next = store.StatusPending, now.Add(wait)
		}
	default:
		a.Status, a.Next = store.StatusFailed, now
	}
	return a, w.finish(ctx, d, sub, a, now)
}

var errCancelled = errors.New("cancelled")

// finish records the attempt and keeps the subscription's failure streak (auto-disable).
func (w *Worker) finish(ctx context.Context, d store.Delivery, sub *store.Subscription, a store.Attempt, now time.Time) error {
	if err := store.RecordAttempt(ctx, d.ID, a); err != nil {
		return err
	}
	if sub == nil || d.EventType == TestEventType {
		return nil
	}
	if a.Status == store.StatusSucceeded {
		return store.MarkSuccess(ctx, sub.ID)
	}
	disabled, err := store.MarkFailure(ctx, sub.ID, now, w.cfg.DisableAfter, w.cfg.DisableMinFailures)
	if err != nil {
		return err
	}
	if disabled {
		slog.Warn("notification subscription disabled after failing deliveries", "subscription", sub.ID, "org", sub.OrgID)
		return store.CancelPending(ctx, sub.ID, "the subscription was disabled after failing deliveries")
	}
	return nil
}

// TransformOf is the jq program of a subscription: its custom transform, else its preset's template.
func TransformOf(preset, custom string) string {
	if custom != "" {
		return custom
	}
	return transform.Template(preset)
}

// VarsOf are a subscription's jq variables: non-secret target fields and its id/name.
func VarsOf(s *store.Subscription) transform.Vars {
	target := map[string]any{"chatId": s.Target.ChatID, "method": s.Target.Method}
	return transform.Vars{Target: target, Subscription: map[string]any{"id": s.ID.String(), "name": s.Name}}
}
