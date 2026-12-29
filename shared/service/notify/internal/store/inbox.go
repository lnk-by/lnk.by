package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
)

// ---- alerts (docs/INBOX.md) ------------------------------------------------------------------------

// Alert is the stored state of one alert: an organization × key × subject, open or resolved.
type Alert struct {
	ID         uuid.UUID
	OrgID      uuid.UUID
	Key        string
	Subject    string
	Severity   string
	Audience   string
	UserID     *uuid.UUID
	Title      string
	Body       string
	Link       string
	Params     []byte // JSON object
	RaisedAt   time.Time
	SeenAt     time.Time
	ResolvedAt *time.Time
}

const alertCols = `id, org_id, key, subject, severity, audience, user_id, title, body, link, params, raised_at, seen_at, resolved_at`

// LockAlertKey serializes the rule runs of one alert key (several servers may run the alert job).
func LockAlertKey(ctx context.Context, tx pgx.Tx, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.alert:' || $1))`, key)
	return err
}

// AlertsOfKey returns every stored alert of a key.
func AlertsOfKey(ctx context.Context, tx pgx.Tx, key string) ([]Alert, error) {
	return AlertsOfOrgKey(ctx, tx, nil, key)
}

// AlertsOfOrgKey is AlertsOfKey limited to one organization (nil: every organization).
func AlertsOfOrgKey(ctx context.Context, tx pgx.Tx, org *uuid.UUID, key string) ([]Alert, error) {
	rows, err := tx.Query(ctx, `SELECT `+alertCols+` FROM notify.alert WHERE key = $1 AND ($2::uuid IS NULL OR org_id = $2)`, key, org)
	if err != nil {
		return nil, fmt.Errorf("failed to load alerts: %w", err)
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.OrgID, &a.Key, &a.Subject, &a.Severity, &a.Audience, &a.UserID, &a.Title, &a.Body, &a.Link,
			&a.Params, &a.RaisedAt, &a.SeenAt, &a.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RaiseAlert stores a (newly) raised alert: a new row, or a resolved one opened again.
func RaiseAlert(ctx context.Context, tx pgx.Tx, a *Alert) error {
	_, err := tx.Exec(ctx, `INSERT INTO notify.alert (`+alertCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12, NULL)
		ON CONFLICT (org_id, key, subject) DO UPDATE SET id = EXCLUDED.id, severity = EXCLUDED.severity, audience = EXCLUDED.audience,
			user_id = EXCLUDED.user_id, title = EXCLUDED.title, body = EXCLUDED.body, link = EXCLUDED.link, params = EXCLUDED.params,
			raised_at = EXCLUDED.raised_at, seen_at = EXCLUDED.seen_at, resolved_at = NULL`,
		a.ID, a.OrgID, a.Key, a.Subject, a.Severity, a.Audience, a.UserID, a.Title, a.Body, a.Link, a.Params, a.RaisedAt)
	if err != nil {
		return fmt.Errorf("failed to raise an alert: %w", err)
	}
	return nil
}

// RefreshAlert records that an alert's condition still holds (reopen: it had been resolved within the
// cool-down): its text follows the latest run, and so does the text of its latest inbox item, which is
// unresolved again — no new item, no new notification.
func RefreshAlert(ctx context.Context, tx pgx.Tx, a *Alert, reopen bool) error {
	if _, err := tx.Exec(ctx, `UPDATE notify.alert SET severity = $2, audience = $3, user_id = $4, title = $5, body = $6, link = $7, params = $8,
			seen_at = $9, resolved_at = NULL WHERE id = $1`,
		a.ID, a.Severity, a.Audience, a.UserID, a.Title, a.Body, a.Link, a.Params, a.SeenAt); err != nil {
		return fmt.Errorf("failed to refresh an alert: %w", err)
	}
	cond := "resolved_at IS NULL"
	if reopen {
		cond = "true"
	}
	_, err := tx.Exec(ctx, `UPDATE notify.inbox_item SET severity = $2, title = left($3, 200), body = $4, link = $5, params = $6, resolved_at = NULL
		WHERE id = (SELECT id FROM notify.inbox_item WHERE alert_id = $1 ORDER BY created_at DESC LIMIT 1) AND `+cond+`
			AND (resolved_at IS NOT NULL OR severity <> $2 OR title <> left($3, 200) OR body <> $4 OR link <> $5 OR params <> $6::jsonb)`,
		a.ID, a.Severity, a.Title, a.Body, a.Link, a.Params)
	if err != nil {
		return fmt.Errorf("failed to refresh an alert's inbox item: %w", err)
	}
	return nil
}

// ResolveAlert marks an alert and its inbox items resolved.
func ResolveAlert(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE notify.alert SET resolved_at = $2 WHERE id = $1 AND resolved_at IS NULL`, id, now); err != nil {
		return fmt.Errorf("failed to resolve an alert: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE notify.inbox_item SET resolved_at = $2 WHERE alert_id = $1 AND resolved_at IS NULL`, id, now); err != nil {
		return fmt.Errorf("failed to resolve an alert's inbox items: %w", err)
	}
	return nil
}

// ---- inbox -----------------------------------------------------------------------------------------

// InboxItem is one stored inbox item.
type InboxItem struct {
	ID         uuid.UUID
	OrgID      *uuid.UUID
	Audience   string
	UserID     *uuid.UUID
	Severity   string
	Title      string
	Body       string
	Link       string
	Source     string
	Params     []byte
	AlertID    *uuid.UUID
	EventID    *uuid.UUID
	CreatedAt  time.Time
	ResolvedAt *time.Time
	Read       bool // for the reader the list was made for
}

// InsertInboxItem adds an item; one from an event already delivered (same event id) is not added again.
// An item of an alert resolved meanwhile is stored resolved.
func InsertInboxItem(ctx context.Context, ex Execer, it *InboxItem) error {
	if it.ID == uuid.Nil {
		it.ID = uuid.Must(uuid.NewV4())
	}
	params := it.Params
	if len(params) == 0 {
		params = []byte("{}")
	}
	_, err := ex.Exec(ctx, `INSERT INTO notify.inbox_item (id, org_id, audience, user_id, severity, title, body, link, source, params, alert_id, event_id, created_at, resolved_at)
		VALUES ($1, $2, $3, $4, $5, left($6, 200), $7, $8, $9, $10, $11, $12, $13,
			(SELECT a.resolved_at FROM notify.alert a WHERE a.id = $11::uuid))
		ON CONFLICT (event_id) DO NOTHING`,
		it.ID, it.OrgID, it.Audience, it.UserID, it.Severity, it.Title, it.Body, it.Link, it.Source, params, it.AlertID, it.EventID, it.CreatedAt)
	if err != nil {
		return fmt.Errorf("failed to add an inbox item: %w", err)
	}
	return nil
}

// InsertInboxItemNow adds an item on a pooled connection.
func InsertInboxItemNow(ctx context.Context, it *InboxItem) error {
	_, err := withConn(ctx, func(q querier) (int, error) { return 0, InsertInboxItem(ctx, q, it) })
	return err
}

// Reader is who reads the inbox: a user, in an organization (nil: none selected) as an admin or not.
type Reader struct {
	UserID uuid.UUID
	OrgID  *uuid.UUID
	Admin  bool
}

// visible is the WHERE clause of the items a reader may see ($1 user, $2 org, $3 admin), not muted.
const visible = `((i.org_id = $2::uuid AND (i.audience = 'members' OR (i.audience IN ('admins', 'user_admins') AND $3::bool)))
		OR (i.audience IN ('user', 'user_admins') AND i.user_id = $1::uuid)
		OR i.audience = 'everyone')
	AND NOT EXISTS (SELECT 1 FROM notify.inbox_mute m WHERE m.user_id = $1::uuid AND m.key = i.source)`

// unread: not read by the reader ($1) and not resolved.
const unread = `NOT EXISTS (SELECT 1 FROM notify.inbox_read r WHERE r.item_id = i.id AND r.user_id = $1::uuid) AND i.resolved_at IS NULL`

// InboxQuery narrows a list.
type InboxQuery struct {
	UnreadOnly bool
	Severity   string     // "" = any
	Before     *time.Time // keyset cursor (created_at, id)
	BeforeID   uuid.UUID
	Limit      int
}

// ListInbox returns a reader's items, newest first.
func ListInbox(ctx context.Context, r Reader, q InboxQuery) ([]InboxItem, error) {
	return withConn(ctx, func(qr querier) ([]InboxItem, error) {
		rows, err := qr.Query(ctx, `SELECT i.id, i.org_id, i.audience, i.user_id, i.severity, i.title, i.body, i.link, i.source, i.params,
				i.alert_id, i.event_id, i.created_at, i.resolved_at,
				EXISTS (SELECT 1 FROM notify.inbox_read r WHERE r.item_id = i.id AND r.user_id = $1::uuid)
			FROM notify.inbox_item i
			WHERE `+visible+`
				AND (NOT $4::bool OR (`+unread+`))
				AND ($5::text = '' OR i.severity = $5)
				AND ($6::timestamptz IS NULL OR (i.created_at, i.id) < ($6, $7::uuid))
			ORDER BY i.created_at DESC, i.id DESC LIMIT $8`,
			r.UserID, r.OrgID, r.Admin, q.UnreadOnly, q.Severity, q.Before, q.BeforeID, q.Limit)
		if err != nil {
			return nil, fmt.Errorf("failed to list the inbox: %w", err)
		}
		defer rows.Close()
		out := []InboxItem{}
		for rows.Next() {
			var it InboxItem
			if err := rows.Scan(&it.ID, &it.OrgID, &it.Audience, &it.UserID, &it.Severity, &it.Title, &it.Body, &it.Link, &it.Source, &it.Params,
				&it.AlertID, &it.EventID, &it.CreatedAt, &it.ResolvedAt, &it.Read); err != nil {
				return nil, err
			}
			out = append(out, it)
		}
		return out, rows.Err()
	})
}

// UnreadCount counts a reader's unread, unresolved items.
func UnreadCount(ctx context.Context, r Reader) (int, error) {
	return withConn(ctx, func(q querier) (int, error) {
		var n int
		err := q.QueryRow(ctx, `SELECT count(*) FROM notify.inbox_item i WHERE `+visible+` AND `+unread, r.UserID, r.OrgID, r.Admin).Scan(&n)
		return n, err
	})
}

// MarkRead marks one item read for the reader; ErrNotFound when the reader can't see it.
func MarkRead(ctx context.Context, r Reader, id uuid.UUID) error {
	_, err := withConn(ctx, func(q querier) (int, error) {
		var found bool
		err := q.QueryRow(ctx, `WITH it AS (SELECT i.id FROM notify.inbox_item i WHERE i.id = $4 AND `+visible+`),
				ins AS (INSERT INTO notify.inbox_read (item_id, user_id) SELECT id, $1 FROM it ON CONFLICT DO NOTHING)
			SELECT EXISTS (SELECT 1 FROM it)`, r.UserID, r.OrgID, r.Admin, id).Scan(&found)
		if err == nil && !found {
			err = ErrNotFound
		}
		return 0, err
	})
	return err
}

// MarkAllRead marks every item the reader sees read; returns how many were unread.
func MarkAllRead(ctx context.Context, r Reader) (int64, error) {
	return withConn(ctx, func(q querier) (int64, error) {
		tag, err := q.Exec(ctx, `INSERT INTO notify.inbox_read (item_id, user_id)
			SELECT i.id, $1 FROM notify.inbox_item i WHERE `+visible+`
			ON CONFLICT DO NOTHING`, r.UserID, r.OrgID, r.Admin)
		return tag.RowsAffected(), err
	})
}

// Mutes lists the alert keys a user muted.
func Mutes(ctx context.Context, userID uuid.UUID) ([]string, error) {
	return withConn(ctx, func(q querier) ([]string, error) {
		rows, err := q.Query(ctx, `SELECT key FROM notify.inbox_mute WHERE user_id = $1 ORDER BY key`, userID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return nil, err
			}
			out = append(out, k)
		}
		return out, rows.Err()
	})
}

// SetMute mutes (on) or unmutes an alert key for a user.
func SetMute(ctx context.Context, userID uuid.UUID, key string, on bool) error {
	_, err := withConn(ctx, func(q querier) (int, error) {
		sql := `DELETE FROM notify.inbox_mute WHERE user_id = $1 AND key = $2`
		if on {
			sql = `INSERT INTO notify.inbox_mute (user_id, key) VALUES ($1, $2) ON CONFLICT DO NOTHING`
		}
		_, err := q.Exec(ctx, sql, userID, key)
		return 0, err
	})
	return err
}

// PurgeInbox deletes inbox items created before `before` — except the item of an alert still open, which
// stays as long as the problem does — and alerts resolved before it.
func PurgeInbox(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := InTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM notify.inbox_item i WHERE i.created_at < $1
			AND (i.resolved_at IS NOT NULL OR i.alert_id IS NULL
				OR NOT EXISTS (SELECT 1 FROM notify.alert a WHERE a.id = i.alert_id AND a.resolved_at IS NULL))`, before)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		_, err = tx.Exec(ctx, `DELETE FROM notify.alert WHERE resolved_at < $1`, before)
		return err
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return n, fmt.Errorf("failed to purge the inbox: %w", err)
	}
	return n, err
}
