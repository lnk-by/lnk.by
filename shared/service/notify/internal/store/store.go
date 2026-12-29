// Package store is the notification module's SQL: the only code that touches schema notify.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/notify/internal/send"
)

// ErrNotFound: no such row in the organization.
var ErrNotFound = service.ErrNotFound

// Execer runs a statement: *pgxpool.Conn, pgx.Tx and pgx.Conn all are.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// querier is Execer plus queries.
type querier interface {
	Execer
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func withConn[T any](ctx context.Context, f func(q querier) (T, error)) (T, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	defer conn.Release()
	return f(conn)
}

// InTx runs f in a transaction.
func InTx(ctx context.Context, f func(tx pgx.Tx) error) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- subscriptions ----------------------------------------------------------------------------------

// Subscription is a stored subscription, secrets included.
type Subscription struct {
	ID                  uuid.UUID
	OrgID               uuid.UUID
	Name                string
	Enabled             bool
	EventTypes          []string
	Filter              string
	Preset              string
	Transform           string
	Target              send.Target
	Secret              string
	CreatedBy           *uuid.UUID
	ConsecutiveFailures int
	FailingSince        *time.Time
	DisabledReason      string
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

const subCols = `id, org_id, name, enabled, event_types, filter, preset, transform, target, secret, created_by,
	consecutive_failures, failing_since, disabled_reason, created_at, updated_at`

func scanSub(row pgx.Row) (*Subscription, error) {
	s := &Subscription{}
	var target []byte
	if err := row.Scan(&s.ID, &s.OrgID, &s.Name, &s.Enabled, &s.EventTypes, &s.Filter, &s.Preset, &s.Transform, &target, &s.Secret,
		&s.CreatedBy, &s.ConsecutiveFailures, &s.FailingSince, &s.DisabledReason, &s.CreatedAt, &s.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := json.Unmarshal(target, &s.Target); err != nil {
		return nil, fmt.Errorf("bad target of subscription %s: %w", s.ID, err)
	}
	return s, nil
}

// CreateSubscription inserts s (ID, timestamps set here).
func CreateSubscription(ctx context.Context, s *Subscription) error {
	target, err := json.Marshal(s.Target)
	if err != nil {
		return err
	}
	s.ID = uuid.Must(uuid.NewV4())
	_, err = withConn(ctx, func(q querier) (*Subscription, error) {
		got, err := scanSub(q.QueryRow(ctx, `INSERT INTO notify.subscription (id, org_id, name, enabled, event_types, filter, preset, transform, target, secret, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING `+subCols,
			s.ID, s.OrgID, s.Name, s.Enabled, s.EventTypes, s.Filter, s.Preset, s.Transform, target, s.Secret, s.CreatedBy))
		if err == nil {
			*s = *got
		}
		return got, err
	})
	if err != nil {
		return fmt.Errorf("failed to create subscription: %w", err)
	}
	return nil
}

// GetSubscription returns a subscription of an organization (orgID nil: any; the worker).
func GetSubscription(ctx context.Context, orgID *uuid.UUID, id uuid.UUID) (*Subscription, error) {
	return withConn(ctx, func(q querier) (*Subscription, error) {
		return scanSub(q.QueryRow(ctx, `SELECT `+subCols+` FROM notify.subscription WHERE id = $1 AND ($2::uuid IS NULL OR org_id = $2)`, id, orgID))
	})
}

// ListSubscriptions returns an organization's subscriptions, by name.
func ListSubscriptions(ctx context.Context, orgID uuid.UUID) ([]Subscription, error) {
	return withConn(ctx, func(q querier) ([]Subscription, error) {
		return listSubs(ctx, q, `SELECT `+subCols+` FROM notify.subscription WHERE org_id = $1 ORDER BY lower(name), created_at`, orgID)
	})
}

// MatchingSubscriptions returns an organization's enabled subscriptions to an event type.
func MatchingSubscriptions(ctx context.Context, q querier, orgID uuid.UUID, eventType string) ([]Subscription, error) {
	return listSubs(ctx, q, `SELECT `+subCols+` FROM notify.subscription WHERE org_id = $1 AND enabled AND $2::text = ANY(event_types) ORDER BY created_at`, orgID, eventType)
}

func listSubs(ctx context.Context, q querier, sql string, args ...any) ([]Subscription, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscriptions: %w", err)
	}
	defer rows.Close()
	out := []Subscription{}
	for rows.Next() {
		s, err := scanSub(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// UpdateSubscription saves the editable fields of s. Re-enabling clears the failure streak.
func UpdateSubscription(ctx context.Context, s *Subscription) error {
	target, err := json.Marshal(s.Target)
	if err != nil {
		return err
	}
	got, err := withConn(ctx, func(q querier) (*Subscription, error) {
		return scanSub(q.QueryRow(ctx, `UPDATE notify.subscription SET name = $3, enabled = $4, event_types = $5, filter = $6, preset = $7,
				transform = $8, target = $9, updated_at = now(),
				consecutive_failures = CASE WHEN $4 AND NOT enabled THEN 0 ELSE consecutive_failures END,
				failing_since = CASE WHEN $4 AND NOT enabled THEN NULL ELSE failing_since END,
				disabled_reason = CASE WHEN $4 THEN '' ELSE disabled_reason END
			WHERE id = $1 AND org_id = $2 RETURNING `+subCols,
			s.ID, s.OrgID, s.Name, s.Enabled, s.EventTypes, s.Filter, s.Preset, s.Transform, target))
	})
	if err != nil {
		return err
	}
	*s = *got
	return nil
}

// SetSecret replaces a subscription's signing secret.
func SetSecret(ctx context.Context, orgID, id uuid.UUID, secret string) error {
	_, err := withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `UPDATE notify.subscription SET secret = $3, updated_at = now() WHERE id = $1 AND org_id = $2`, id, orgID, secret)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrNotFound
		}
		return tag.RowsAffected(), err
	})
	return err
}

// DeleteSubscription deletes a subscription and its delivery log.
func DeleteSubscription(ctx context.Context, orgID, id uuid.UUID) error {
	_, err := withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `DELETE FROM notify.subscription WHERE id = $1 AND org_id = $2`, id, orgID)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrNotFound
		}
		return tag.RowsAffected(), err
	})
	return err
}

// CountSubscriptions counts an organization's subscriptions.
func CountSubscriptions(ctx context.Context, orgID uuid.UUID) (int, error) {
	return withConn(ctx, func(q querier) (int, error) {
		var n int
		err := q.QueryRow(ctx, `SELECT count(*) FROM notify.subscription WHERE org_id = $1`, orgID).Scan(&n)
		return n, err
	})
}

// DeleteOrg removes everything of an organization.
func DeleteOrg(ctx context.Context, orgID uuid.UUID) error {
	return InTx(ctx, func(tx pgx.Tx) error {
		for _, sql := range []string{
			`DELETE FROM notify.delivery WHERE org_id = $1`,
			`DELETE FROM notify.outbox WHERE org_id = $1`,
			`DELETE FROM notify.subscription WHERE org_id = $1`,
			`DELETE FROM notify.inbox_item WHERE org_id = $1`,
			`DELETE FROM notify.alert WHERE org_id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, orgID); err != nil {
				return err
			}
		}
		return nil
	})
}

// MarkSuccess ends a subscription's failure streak.
func MarkSuccess(ctx context.Context, id uuid.UUID) error {
	_, err := withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `UPDATE notify.subscription SET consecutive_failures = 0, failing_since = NULL WHERE id = $1 AND (consecutive_failures <> 0 OR failing_since IS NOT NULL)`, id)
		return tag.RowsAffected(), err
	})
	return err
}

// MarkFailure counts a failed attempt; a subscription failing for at least disableAfter with at least
// minFailures failed attempts is disabled. Returns whether this call disabled it.
func MarkFailure(ctx context.Context, id uuid.UUID, now time.Time, disableAfter time.Duration, minFailures int) (bool, error) {
	return withConn(ctx, func(q querier) (bool, error) {
		var disabled bool
		err := q.QueryRow(ctx, `WITH old AS (SELECT id, enabled, failing_since, consecutive_failures FROM notify.subscription WHERE id = $1 FOR UPDATE),
			upd AS (SELECT id, enabled AND COALESCE(failing_since, $2) <= $2 - $3::interval AND consecutive_failures + 1 >= $4 AS disable,
				COALESCE(failing_since, $2) AS since FROM old)
			UPDATE notify.subscription s SET
				consecutive_failures = s.consecutive_failures + 1,
				failing_since = upd.since,
				enabled = s.enabled AND NOT upd.disable,
				disabled_reason = CASE WHEN upd.disable
					THEN 'Disabled automatically: every delivery failed since ' || to_char(upd.since AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') || ' UTC'
					ELSE s.disabled_reason END
			FROM upd WHERE s.id = upd.id
			RETURNING upd.disable`,
			id, now, fmt.Sprintf("%d seconds", int64(disableAfter.Seconds())), minFailures).Scan(&disabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return disabled, err
	})
}

// ---- outbox -----------------------------------------------------------------------------------------

// OutboxRow is a published event.
type OutboxRow struct {
	ID        uuid.UUID
	OrgID     uuid.UUID
	Type      string
	Payload   []byte // the envelope
	Relay     *send.Relay
	DedupeKey string    // "" = none
	CreatedAt time.Time // set by the database
}

// InboxEventType is delivered to the organization's inbox whether or not a subscription listens to it
// (docs/INBOX.md).
const InboxEventType = "system.alert"

// insertOutboxSQL writes an event only when someone listens: an enabled subscription of the organization
// to its type, a page's own relay, or the inbox (system.alert). A pending duplicate (same dedupe key) is
// dropped.
const insertOutboxSQL = `INSERT INTO notify.outbox (id, org_id, type, payload, relay, dedupe_key)
	SELECT $1::uuid, $2::uuid, $3::text, $4::jsonb, $5::jsonb, NULLIF($6::text, '')
	WHERE $5::jsonb IS NOT NULL OR $3::text = '` + InboxEventType + `' OR EXISTS (SELECT 1 FROM notify.subscription s WHERE s.org_id = $2::uuid AND s.enabled AND $3::text = ANY(s.event_types))
	ON CONFLICT (dedupe_key) DO NOTHING`

// OutboxStmt is the insert of r, to run in a caller's batch or transaction.
func OutboxStmt(r OutboxRow) (db.Stmt, error) {
	var relay []byte
	if r.Relay != nil {
		var err error
		if relay, err = json.Marshal(r.Relay); err != nil {
			return db.Stmt{}, err
		}
	}
	return db.Stmt{SQL: insertOutboxSQL, Args: []any{r.ID, r.OrgID, r.Type, r.Payload, relay, r.DedupeKey}}, nil
}

// InsertOutbox writes r with ex (a transaction or a connection).
func InsertOutbox(ctx context.Context, ex Execer, r OutboxRow) error {
	st, err := OutboxStmt(r)
	if err != nil {
		return err
	}
	if _, err := ex.Exec(ctx, st.SQL, st.Args...); err != nil {
		return fmt.Errorf("failed to write the event to the outbox: %w", err)
	}
	return nil
}

// InsertOutboxNow writes r on a pooled connection.
func InsertOutboxNow(ctx context.Context, r OutboxRow) error {
	_, err := withConn(ctx, func(q querier) (int, error) { return 0, InsertOutbox(ctx, q, r) })
	return err
}

// ClaimEvents locks up to limit pending events (not clicks), oldest first, skipping rows another worker
// holds. They are deleted when tx commits.
func ClaimEvents(ctx context.Context, tx pgx.Tx, limit int) ([]OutboxRow, error) {
	rows, err := tx.Query(ctx, `DELETE FROM notify.outbox WHERE id IN (
			SELECT id FROM notify.outbox WHERE type <> 'link.clicked' ORDER BY created_at LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING id, org_id, type, payload, relay, created_at`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to claim events: %w", err)
	}
	return scanOutbox(rows)
}

// DueClickOrgs lists organizations with clicks ready to batch: the oldest waited window, or max are waiting.
func DueClickOrgs(ctx context.Context, oldest time.Time, max int) ([]uuid.UUID, error) {
	return withConn(ctx, func(q querier) ([]uuid.UUID, error) { return dueClickOrgs(ctx, q, oldest, max) })
}

func dueClickOrgs(ctx context.Context, q querier, oldest time.Time, max int) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT org_id FROM notify.outbox WHERE type = 'link.clicked'
		GROUP BY org_id HAVING min(created_at) <= $1 OR count(*) >= $2 LIMIT 100`, oldest, max)
	if err != nil {
		return nil, fmt.Errorf("failed to find due clicks: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ClaimClicks locks and deletes (on commit) up to limit of an organization's oldest clicks.
func ClaimClicks(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, limit int) ([]OutboxRow, error) {
	rows, err := tx.Query(ctx, `DELETE FROM notify.outbox WHERE id IN (
			SELECT id FROM notify.outbox WHERE type = 'link.clicked' AND org_id = $1 ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING id, org_id, type, payload, relay, created_at`, orgID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to claim clicks: %w", err)
	}
	out, err := scanOutbox(rows)
	if err != nil {
		return nil, err
	}
	// DELETE … RETURNING has no order; batches list clicks oldest first
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func scanOutbox(rows pgx.Rows) ([]OutboxRow, error) {
	defer rows.Close()
	var out []OutboxRow
	for rows.Next() {
		var r OutboxRow
		var relay []byte
		if err := rows.Scan(&r.ID, &r.OrgID, &r.Type, &r.Payload, &relay, &r.CreatedAt); err != nil {
			return nil, err
		}
		if relay != nil {
			r.Relay = &send.Relay{}
			if err := json.Unmarshal(relay, r.Relay); err != nil {
				return nil, err
			}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ---- deliveries -------------------------------------------------------------------------------------

// Delivery statuses.
const (
	StatusPending   = "pending"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Delivery is one event (or click batch) to one target.
type Delivery struct {
	ID              uuid.UUID
	OrgID           uuid.UUID
	SubscriptionID  *uuid.UUID
	EventID         uuid.UUID
	EventType       string
	EventCount      int
	Payload         []byte
	Relay           *send.Relay
	Status          string
	Attempts        int
	NextAttemptAt   time.Time
	LastStatusCode  *int
	LastError       string
	ResponseExcerpt string
	DurationMS      *int
	DeliveredAt     *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const deliveryCols = `id, org_id, subscription_id, event_id, event_type, event_count, payload, relay, status, attempts,
	next_attempt_at, last_status_code, last_error, response_excerpt, duration_ms, delivered_at, created_at, updated_at`

func scanDelivery(row pgx.Row) (*Delivery, error) {
	d := &Delivery{}
	var relay []byte
	if err := row.Scan(&d.ID, &d.OrgID, &d.SubscriptionID, &d.EventID, &d.EventType, &d.EventCount, &d.Payload, &relay, &d.Status, &d.Attempts,
		&d.NextAttemptAt, &d.LastStatusCode, &d.LastError, &d.ResponseExcerpt, &d.DurationMS, &d.DeliveredAt, &d.CreatedAt, &d.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if relay != nil {
		d.Relay = &send.Relay{}
		if err := json.Unmarshal(relay, d.Relay); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// InsertDelivery adds a delivery (ID set here when empty).
func InsertDelivery(ctx context.Context, ex Execer, d *Delivery) error {
	if d.ID == uuid.Nil {
		d.ID = uuid.Must(uuid.NewV4())
	}
	if d.Status == "" {
		d.Status = StatusPending
	}
	if d.EventCount == 0 {
		d.EventCount = 1
	}
	var relay []byte
	if d.Relay != nil {
		relay, _ = json.Marshal(d.Relay)
	}
	_, err := ex.Exec(ctx, `INSERT INTO notify.delivery (id, org_id, subscription_id, event_id, event_type, event_count, payload, relay, status, next_attempt_at, last_error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		d.ID, d.OrgID, d.SubscriptionID, d.EventID, d.EventType, d.EventCount, d.Payload, relay, d.Status, d.NextAttemptAt, d.LastError)
	if err != nil {
		return fmt.Errorf("failed to add a delivery: %w", err)
	}
	return nil
}

// InsertDeliveryNow adds a delivery on a pooled connection.
func InsertDeliveryNow(ctx context.Context, d *Delivery) error {
	_, err := withConn(ctx, func(q querier) (int, error) { return 0, InsertDelivery(ctx, q, d) })
	return err
}

// ClaimDue leases up to limit due deliveries: their next_attempt_at moves to now+lease, so a worker that
// dies mid-send leaves them to another after the lease. SKIP LOCKED keeps workers off each other's rows.
func ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]Delivery, error) {
	return withConn(ctx, func(q querier) ([]Delivery, error) {
		rows, err := q.Query(ctx, `UPDATE notify.delivery SET next_attempt_at = $2, updated_at = now() WHERE id IN (
				SELECT id FROM notify.delivery WHERE status = 'pending' AND next_attempt_at <= $1
				ORDER BY next_attempt_at LIMIT $3 FOR UPDATE SKIP LOCKED)
			RETURNING `+deliveryCols, now, now.Add(lease), limit)
		if err != nil {
			return nil, fmt.Errorf("failed to claim deliveries: %w", err)
		}
		defer rows.Close()
		var out []Delivery
		for rows.Next() {
			d, err := scanDelivery(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, *d)
		}
		return out, rows.Err()
	})
}

// Attempt is the outcome of one try, recorded on the delivery.
type Attempt struct {
	Status     string // the delivery's new status
	Attempts   int
	Next       time.Time // next try when still pending
	StatusCode int
	Error      string
	Excerpt    string
	Duration   time.Duration
	Delivered  *time.Time
}

// RecordAttempt stores an attempt's outcome.
func RecordAttempt(ctx context.Context, id uuid.UUID, a Attempt) error {
	var code *int
	if a.StatusCode != 0 {
		code = &a.StatusCode
	}
	ms := int(a.Duration.Milliseconds())
	_, err := withConn(ctx, func(q querier) (int, error) {
		_, err := q.Exec(ctx, `UPDATE notify.delivery SET status = $2, attempts = $3, next_attempt_at = $4, last_status_code = $5,
				last_error = $6, response_excerpt = $7, duration_ms = $8, delivered_at = $9, updated_at = now()
			WHERE id = $1`, id, a.Status, a.Attempts, a.Next, code, a.Error, a.Excerpt, ms, a.Delivered)
		return 0, err
	})
	if err != nil {
		return fmt.Errorf("failed to record a delivery attempt: %w", err)
	}
	return nil
}

// ListDeliveries returns a subscription's deliveries, newest first (status "" = all; before = page cursor).
func ListDeliveries(ctx context.Context, orgID, subID uuid.UUID, status string, before *time.Time, limit int) ([]Delivery, error) {
	return withConn(ctx, func(q querier) ([]Delivery, error) {
		rows, err := q.Query(ctx, `SELECT `+deliveryCols+` FROM notify.delivery
			WHERE org_id = $1 AND subscription_id = $2 AND ($3 = '' OR status = $3) AND ($4::timestamptz IS NULL OR created_at < $4)
			ORDER BY created_at DESC LIMIT $5`, orgID, subID, status, before, limit)
		if err != nil {
			return nil, fmt.Errorf("failed to list deliveries: %w", err)
		}
		defer rows.Close()
		out := []Delivery{}
		for rows.Next() {
			d, err := scanDelivery(rows)
			if err != nil {
				return nil, err
			}
			out = append(out, *d)
		}
		return out, rows.Err()
	})
}

// GetDelivery returns one delivery of an organization.
func GetDelivery(ctx context.Context, orgID, id uuid.UUID) (*Delivery, error) {
	return withConn(ctx, func(q querier) (*Delivery, error) {
		return scanDelivery(q.QueryRow(ctx, `SELECT `+deliveryCols+` FROM notify.delivery WHERE id = $1 AND org_id = $2`, id, orgID))
	})
}

// Requeue makes a finished delivery pending again, due now, with a fresh attempt budget.
func Requeue(ctx context.Context, orgID, id uuid.UUID, now time.Time) error {
	_, err := withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `UPDATE notify.delivery SET status = 'pending', attempts = 0, next_attempt_at = $3, updated_at = now()
			WHERE id = $1 AND org_id = $2 AND status <> 'pending'`, id, orgID, now)
		if err == nil && tag.RowsAffected() == 0 {
			err = ErrNotFound
		}
		return tag.RowsAffected(), err
	})
	return err
}

// EventStatus is the latest state of the deliveries of an event.
type EventStatus struct {
	Status     string
	Attempts   int
	LastError  string
	StatusCode *int
}

// RelayStatus returns, per event id, the state of its form-relay delivery (events without one are absent).
func RelayStatus(ctx context.Context, orgID uuid.UUID, eventIDs []uuid.UUID) (map[uuid.UUID]EventStatus, error) {
	return withConn(ctx, func(q querier) (map[uuid.UUID]EventStatus, error) {
		out := map[uuid.UUID]EventStatus{}
		if len(eventIDs) == 0 {
			return out, nil
		}
		rows, err := q.Query(ctx, `SELECT event_id, status, attempts, last_error, last_status_code FROM notify.delivery
			WHERE org_id = $1 AND subscription_id IS NULL AND event_id = ANY($2)`, orgID, eventIDs)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var s EventStatus
			if err := rows.Scan(&id, &s.Status, &s.Attempts, &s.LastError, &s.StatusCode); err != nil {
				return nil, err
			}
			out[id] = s
		}
		return out, rows.Err()
	})
}

// CancelPending cancels a subscription's pending deliveries (it was disabled).
func CancelPending(ctx context.Context, subID uuid.UUID, reason string) error {
	_, err := withConn(ctx, func(q querier) (int, error) {
		_, err := q.Exec(ctx, `UPDATE notify.delivery SET status = 'cancelled', last_error = $2, updated_at = now() WHERE subscription_id = $1 AND status = 'pending'`, subID, reason)
		return 0, err
	})
	return err
}

// PurgeDeliveries deletes finished deliveries older than before.
func PurgeDeliveries(ctx context.Context, before time.Time) (int64, error) {
	return withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `DELETE FROM notify.delivery WHERE status <> 'pending' AND created_at < $1`, before)
		return tag.RowsAffected(), err
	})
}

// PendingByType counts an organization's undispatched events per type.
func PendingByType(ctx context.Context, orgID uuid.UUID) (map[string]int, error) {
	return withConn(ctx, func(q querier) (map[string]int, error) {
		rows, err := q.Query(ctx, `SELECT type, count(*) FROM notify.outbox WHERE org_id = $1 GROUP BY type`, orgID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[string]int{}
		for rows.Next() {
			var t string
			var n int
			if err := rows.Scan(&t, &n); err != nil {
				return nil, err
			}
			out[t] = n
		}
		return out, rows.Err()
	})
}
