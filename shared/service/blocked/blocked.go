// Package blocked logs shorten attempts that screening automatically refused (a phishing/
// malware target, or a brand-reserved short code) and lets a superadmin override false
// positives. An entry with status 'allowed' is an override: screening then lets that value
// through. Entries are deduped per (kind, norm) with an attempt counter.
package blocked

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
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
	ID             uuid.UUID  `json:"id"`
	Kind           string     `json:"kind"`
	Value          string     `json:"value"`
	Reason         string     `json:"reason"`
	Detector       string     `json:"detector,omitempty"`
	OrganizationID *uuid.UUID `json:"organizationId,omitempty"`
	Attempts       int        `json:"attempts"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

// norm is the match key: a lowercased/trimmed target URL, or the confusable skeleton of a code.
func norm(kind, value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if kind == KindShortcode {
		return urlrisk.Skeleton(v)
	}
	return v
}

const cols = "id, kind, value, reason, detector, organization_id, attempts, status, created_at, updated_at"

func scan(row pgx.Row) (*Attempt, error) {
	var a Attempt
	err := row.Scan(&a.ID, &a.Kind, &a.Value, &a.Reason, &a.Detector, &a.OrganizationID, &a.Attempts, &a.Status, &a.CreatedAt, &a.UpdatedAt)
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

// Record logs a block (upsert per kind+norm, bumping the attempt count). It never flips an
// existing 'allowed' override back to blocked. Best-effort: errors are returned but callers
// typically ignore them (the block itself already happened).
func Record(ctx context.Context, kind, value, reason, detector string, orgID *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx,
		`INSERT INTO blocked_attempt (id, kind, value, norm, reason, detector, organization_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 ON CONFLICT (kind, norm) DO UPDATE
		 SET attempts = blocked_attempt.attempts + 1, reason = $5, detector = $6, updated_at = now()
		 WHERE blocked_attempt.status = 'blocked'`,
		service.UUID(), kind, value, norm(kind, value), reason, detector, orgID)
	return err
}

// List returns logged blocks, optionally filtered by status (superadmin review).
func List(ctx context.Context, status string) ([]*Attempt, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx,
		"SELECT "+cols+" FROM blocked_attempt WHERE ($1 = '' OR status = $1) ORDER BY updated_at DESC", status)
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

// SetStatus overrides a block to 'allowed' (false positive) or re-blocks it.
func SetStatus(ctx context.Context, id uuid.UUID, status string, reviewer uuid.UUID) error {
	if status != StatusAllowed && status != StatusBlocked {
		return fmt.Errorf("%w: status must be 'allowed' or 'blocked'", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, "UPDATE blocked_attempt SET status = $2, reviewed_by = $3, updated_at = now() WHERE id = $1", id, status, reviewer)
	if err != nil {
		return fmt.Errorf("failed to update blocked attempt: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: blocked attempt %v", service.ErrNotFound, id)
	}
	return nil
}
