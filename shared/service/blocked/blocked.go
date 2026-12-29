// Package blocked logs shorten attempts that screening automatically refused (a phishing/
// malware target, or a brand-reserved short code) and lets a superadmin override false
// positives. An entry with status 'allowed' is an override: screening then lets that value
// through. Entries are deduped per (kind, norm) with an attempt counter.
package blocked

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/urlrisk"
)

const (
	KindTarget    = "target"
	KindShortcode = "shortcode"

	StatusBlocked = "blocked"
	StatusAllowed = "allowed"
)

// Attempt is one logged block.
type Attempt struct {
	ID               uuid.UUID  `json:"id"`
	Kind             string     `json:"kind"`
	Value            string     `json:"value"`
	Reason           string     `json:"reason"`
	Detector         string     `json:"detector,omitempty"`
	OrganizationID   *uuid.UUID `json:"organizationId,omitempty"`
	OrganizationName string     `json:"organizationName,omitempty"` // resolved for display/filtering
	SubmitterEmail   string     `json:"submitterEmail,omitempty"`   // the account that submitted it ("" = anonymous)
	Attempts         int        `json:"attempts"`
	Status           string     `json:"status"`
	ReviewNote       string     `json:"reviewNote,omitempty"` // superadmin's note when overriding
	ReviewedBy       string     `json:"reviewedBy,omitempty"` // reviewer's email
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

// norm is the match key: a lowercased/trimmed target URL, or the confusable skeleton of a code.
func norm(kind, value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if kind == KindShortcode {
		return urlrisk.Skeleton(v)
	}
	return v
}

// listSQL joins the owning org (name) and the reviewer (email) for display + filtering.
const listSQL = `
	SELECT b.id, b.kind, b.value, b.reason, b.detector, b.organization_id, COALESCE(o.name, ''),
	       COALESCE(sub.email, ''), b.attempts, b.status, b.review_note, COALESCE(rev.email, ''),
	       b.created_at, b.updated_at
	FROM blocked_attempt b
	LEFT JOIN organization o ON o.id = b.organization_id
	LEFT JOIN customer sub ON sub.id = b.customer_id
	LEFT JOIN customer rev ON rev.id = b.reviewed_by
	WHERE ($1 = '' OR b.status = $1)
	ORDER BY b.updated_at DESC`

func scan(row pgx.Row) (*Attempt, error) {
	var a Attempt
	err := row.Scan(&a.ID, &a.Kind, &a.Value, &a.Reason, &a.Detector, &a.OrganizationID, &a.OrganizationName,
		&a.SubmitterEmail, &a.Attempts, &a.Status, &a.ReviewNote, &a.ReviewedBy, &a.CreatedAt, &a.UpdatedAt)
	return &a, err
}

// IsAllowed reports whether a superadmin has overridden a block for this value (so screening
// should let it through). Fails soft: a DB error reports "not allowed" (keep blocking).
func IsAllowed(ctx context.Context, kind, value string) bool {
	conn, err := db.Get(ctx)
	if err != nil {
		return false
	}
	defer conn.Release()

	var status string
	err = conn.QueryRow(ctx, "SELECT status FROM blocked_attempt WHERE kind = $1 AND norm = $2", kind, norm(kind, value)).Scan(&status)
	return err == nil && status == StatusAllowed
}

// Record logs a block: the dedup row per kind+norm (bumping its attempt count) and, in the same
// statement, one blocked_event for the time series (events.go). It never flips an existing 'allowed'
// override back to blocked, and an overridden value adds no event (it was let through). Best-effort:
// errors are returned but callers typically ignore them (the block itself already happened).
func Record(ctx context.Context, kind, value, reason, detector string, orgID, userID *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// On a repeat of the same URL we also refresh customer_id to the latest submitter, so the log
	// reflects who most recently tried it.
	_, err = conn.Exec(ctx,
		`WITH a AS (
			INSERT INTO blocked_attempt (id, kind, value, norm, reason, detector, organization_id, customer_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (kind, norm) DO UPDATE
			SET attempts = blocked_attempt.attempts + 1, reason = $5, detector = $6,
			    organization_id = $7, customer_id = $8, updated_at = now()
			WHERE blocked_attempt.status = 'blocked'
			RETURNING id)
		 INSERT INTO blocked_event (kind, detector, reason, org_id, customer_id, attempt_id)
		 SELECT $2, $6, left($5, 255), $7, $8, a.id FROM a`,
		service.UUID(), kind, value, norm(kind, value), reason, detector, orgID, userID)
	return err
}

// List returns logged blocks, optionally filtered by status (superadmin review).
func List(ctx context.Context, status string) ([]*Attempt, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, listSQL, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list blocked attempts: %w", err)
	}
	defer rows.Close()

	out := []*Attempt{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetStatus overrides a block to 'allowed' (false positive) or re-blocks it, recording the
// reviewer and an optional human note.
func SetStatus(ctx context.Context, id uuid.UUID, status string, reviewer uuid.UUID, note string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	return SetStatusIn(ctx, conn, id, status, reviewer, note)
}

// Execer runs a statement (a pooled connection or a transaction).
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// SetStatusIn is SetStatus inside the caller's connection or transaction (an approved appeal allows the
// value in the decision's transaction, docs/REQUESTS.md).
func SetStatusIn(ctx context.Context, ex Execer, id uuid.UUID, status string, reviewer uuid.UUID, note string) error {
	if status != StatusAllowed && status != StatusBlocked {
		return fmt.Errorf("%w: status must be 'allowed' or 'blocked'", service.ErrValidation)
	}
	tag, err := ex.Exec(ctx, "UPDATE blocked_attempt SET status = $2, reviewed_by = $3, review_note = $4, updated_at = now() WHERE id = $1", id, status, reviewer, note)
	if err != nil {
		return fmt.Errorf("failed to update blocked attempt: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: blocked attempt %v", service.ErrNotFound, id)
	}
	return nil
}

// Querier reads one row (a pooled connection or a transaction).
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Find returns the logged block of a value (matched like screening matches it: a lowercased target URL, the
// confusable skeleton of a short code), or ErrNotFound.
func Find(ctx context.Context, q Querier, kind, value string) (*Attempt, error) {
	if kind != KindTarget && kind != KindShortcode {
		return nil, fmt.Errorf("%w: kind must be %q or %q", service.ErrValidation, KindTarget, KindShortcode)
	}
	var a Attempt
	err := q.QueryRow(ctx, `SELECT id, kind, value, reason, detector, organization_id, attempts, status, created_at, updated_at
		FROM blocked_attempt WHERE kind = $1 AND norm = $2`, kind, norm(kind, value)).
		Scan(&a.ID, &a.Kind, &a.Value, &a.Reason, &a.Detector, &a.OrganizationID, &a.Attempts, &a.Status, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: no block of this %s", service.ErrNotFound, kind)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the blocked attempt: %w", err)
	}
	return &a, nil
}
