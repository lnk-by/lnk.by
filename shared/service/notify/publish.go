package notify

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify/internal/send"
	"github.com/lnk.by/shared/service/notify/internal/store"
)

// Publisher accepts events. It is all a producer needs: the default writes them to the outbox, and a
// future out-of-process deployment can swap in another implementation without touching producers.
type Publisher interface {
	// Publish records e on its own.
	Publish(ctx context.Context, e Event, opts ...Option) error
	// PublishTx records e inside the caller's transaction, so the event exists if and only if the change
	// that caused it commits (the transactional outbox).
	PublishTx(ctx context.Context, tx Tx, e Event, opts ...Option) error
}

// Tx is the part of a database transaction (pgx.Tx) or connection PublishTx needs.
type Tx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Option adjusts one publication.
type Option func(*options)

type options struct {
	relay     *send.Relay
	dedupeKey string
}

// WithFormRelay also delivers a form.submitted event to a landing page's own Submit URL, with its method
// and "Key: Value" header lines, encoded as the page relay always did (docs/NOTIFICATIONS.md).
func WithFormRelay(url, method, headers string) Option {
	return func(o *options) { o.relay = &send.Relay{URL: url, Method: method, Headers: headers} }
}

// WithDedupeKey drops the event when one with the same key is still waiting to be dispatched.
func WithDedupeKey(key string) Option {
	return func(o *options) { o.dedupeKey = key }
}

// Default is the publisher producers use.
var Default Publisher = outboxPublisher{}

// Publish records e with the Default publisher.
func Publish(ctx context.Context, e Event, opts ...Option) error {
	return Default.Publish(ctx, e, opts...)
}

// PublishTx records e inside tx with the Default publisher.
func PublishTx(ctx context.Context, tx Tx, e Event, opts ...Option) error {
	return Default.PublishTx(ctx, tx, e, opts...)
}

// PublishStmt returns the statement that records e, for a producer that already sends a batch of
// statements in one round trip (the click counters): the event costs no extra round trip. Like every
// publication it writes nothing unless a subscription of the organization listens to e's type.
func PublishStmt(e Event, opts ...Option) (db.Stmt, error) {
	row, err := outboxRow(e, opts)
	if err != nil {
		return db.Stmt{}, err
	}
	return store.OutboxStmt(row)
}

type outboxPublisher struct{}

func (outboxPublisher) Publish(ctx context.Context, e Event, opts ...Option) error {
	row, err := outboxRow(e, opts)
	if err != nil {
		return err
	}
	return store.InsertOutboxNow(ctx, row)
}

func (outboxPublisher) PublishTx(ctx context.Context, tx Tx, e Event, opts ...Option) error {
	row, err := outboxRow(e, opts)
	if err != nil {
		return err
	}
	return store.InsertOutbox(ctx, tx, row)
}

func outboxRow(e Event, opts []Option) (store.OutboxRow, error) {
	if err := e.Validate(); err != nil {
		return store.OutboxRow{}, fmt.Errorf("invalid event: %w", err)
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return store.OutboxRow{}, err
	}
	return store.OutboxRow{
		ID: uuid.FromStringOrNil(e.ID), OrgID: uuid.FromStringOrNil(e.OrgID), Type: e.Type,
		Payload: payload, Relay: o.relay, DedupeKey: o.dedupeKey,
	}, nil
}

// PublishAsync publishes e in the background and only logs a failure: for events that must never
// slow down or fail the request that caused them.
func PublishAsync(e Event, opts ...Option) {
	go func() {
		if err := Publish(context.Background(), e, opts...); err != nil {
			logPublishError(e, err)
		}
	}()
}
