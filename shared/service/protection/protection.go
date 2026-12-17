// Package protection manages brand/short-code protections with a superadmin approval
// workflow. An organization requests to protect a domain (so look-alike target URLs are
// flagged by url-risk screening) or a short code (so nobody else can register e.g.
// 302.ws/cnn). Only 'approved' entries are enforced. A superadmin approves or rejects.
package protection

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/urlrisk"
)

const (
	KindDomain    = "domain"
	KindShortcode = "shortcode"

	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusRejected = "rejected"
)

// Entry is one protection request/record.
type Entry struct {
	ID               uuid.UUID  `json:"id"`
	Kind             string     `json:"kind"`
	Value            string     `json:"value"`
	Skeleton         string     `json:"-"`
	OrganizationID   uuid.UUID  `json:"organizationId"`
	OrganizationName string     `json:"organizationName,omitempty"` // resolved for display/filtering
	Status           string     `json:"status"`
	RequestedBy      *uuid.UUID `json:"-"`
	ReviewedBy       *uuid.UUID `json:"-"`
	ReviewNote       string     `json:"reviewNote,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
}

const cols = "id, kind, value, skeleton, organization_id, status, requested_by, reviewed_by, review_note, created_at, updated_at"

func scanEntry(row pgx.Row) (*Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.Kind, &e.Value, &e.Skeleton, &e.OrganizationID, &e.Status,
		&e.RequestedBy, &e.ReviewedBy, &e.ReviewNote, &e.CreatedAt, &e.UpdatedAt)
	return &e, err
}

// list queries additionally resolve the requesting org's name (for display + filtering).
const listSQL = "SELECT p.id, p.kind, p.value, p.skeleton, p.organization_id, p.status, " +
	"p.requested_by, p.reviewed_by, p.review_note, p.created_at, p.updated_at, COALESCE(o.name, '') " +
	"FROM protected_entry p LEFT JOIN organization o ON o.id = p.organization_id "

func scanList(row pgx.Row) (*Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.Kind, &e.Value, &e.Skeleton, &e.OrganizationID, &e.Status,
		&e.RequestedBy, &e.ReviewedBy, &e.ReviewNote, &e.CreatedAt, &e.UpdatedAt, &e.OrganizationName)
	return &e, err
}

// Request creates a pending protection for the org. The value is normalized: a domain is
// reduced to its registrable form, a short code is lower-cased; both get a confusable
// skeleton for matching.
func Request(ctx context.Context, orgID, requestedBy uuid.UUID, kind, value string) (*Entry, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%w: a value is required", service.ErrValidation)
	}
	var skel string
	switch kind {
	case KindDomain:
		reg, s := urlrisk.DomainSkeleton(value)
		if reg == "" || s == "" {
			return nil, fmt.Errorf("%w: %q is not a valid domain", service.ErrValidation, value)
		}
		value, skel = reg, s
	case KindShortcode:
		value = strings.ToLower(value)
		skel = urlrisk.Skeleton(value)
		if skel == "" {
			return nil, fmt.Errorf("%w: %q is not a valid short code", service.ErrValidation, value)
		}
	default:
		return nil, fmt.Errorf("%w: kind must be 'domain' or 'shortcode'", service.ErrValidation)
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	e := &Entry{ID: service.UUID(), Kind: kind, Value: value, Skeleton: skel, OrganizationID: orgID, Status: StatusPending, RequestedBy: &requestedBy}
	row := conn.QueryRow(ctx,
		"INSERT INTO protected_entry (id, kind, value, skeleton, organization_id, status, requested_by) "+
			"VALUES ($1,$2,$3,$4,$5,'pending',$6) RETURNING "+cols,
		e.ID, e.Kind, e.Value, e.Skeleton, e.OrganizationID, requestedBy)
	return scanEntry(row)
}

// ListForOrg returns an org's own protection entries (all statuses).
func ListForOrg(ctx context.Context, orgID uuid.UUID) ([]*Entry, error) {
	return query(ctx, listSQL+"WHERE p.organization_id = $1 ORDER BY p.created_at DESC", orgID)
}

// ListByStatus returns all entries, optionally filtered by status (superadmin review queue).
func ListByStatus(ctx context.Context, status string) ([]*Entry, error) {
	return query(ctx, listSQL+"WHERE ($1 = '' OR p.status = $1) ORDER BY p.created_at DESC", status)
}

func query(ctx context.Context, sql string, args ...any) ([]*Entry, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list protections: %w", err)
	}
	defer rows.Close()

	out := []*Entry{}
	for rows.Next() {
		e, err := scanList(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Approve marks a pending entry approved. A conflicting already-approved protection of the
// same kind+skeleton (another brand got it first) yields ErrConflict.
func Approve(ctx context.Context, id, reviewer uuid.UUID) error {
	if err := review(ctx, id, StatusApproved, reviewer, ""); err != nil {
		return err
	}
	invalidateBrandCache()
	return nil
}

// Reject marks a pending entry rejected, with an optional reviewer note.
func Reject(ctx context.Context, id, reviewer uuid.UUID, note string) error {
	return review(ctx, id, StatusRejected, reviewer, note)
}

func review(ctx context.Context, id uuid.UUID, status string, reviewer uuid.UUID, note string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx,
		"UPDATE protected_entry SET status = $2, reviewed_by = $3, review_note = $4, updated_at = now() WHERE id = $1 AND status = 'pending'",
		id, status, reviewer, note)
	switch {
	case err != nil && strings.Contains(err.Error(), "idx_protected_entry_approved"):
		return fmt.Errorf("%w: that domain/code is already protected by another brand", service.ErrConflict)
	case err != nil:
		return fmt.Errorf("failed to %s protection: %w", status, err)
	case tag.RowsAffected() == 0:
		return fmt.Errorf("%w: no pending protection %v", service.ErrNotFound, id)
	}
	return nil
}

// Delete removes an entry, scoped to an org (nil scope = superadmin, any org).
func Delete(ctx context.Context, id uuid.UUID, orgScope *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx,
		"DELETE FROM protected_entry WHERE id = $1 AND ($2::uuid IS NULL OR organization_id = $2)", id, orgScope)
	if err != nil {
		return fmt.Errorf("failed to delete protection: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: protection %v", service.ErrNotFound, id)
	}
	invalidateBrandCache()
	return nil
}

// LookupShortcode reports whether a short code is protected (by its skeleton) and, if so,
// which org reserved it — so shorturl creation can allow only that org to use it.
func LookupShortcode(ctx context.Context, code string) (owner uuid.UUID, protected bool, err error) {
	skel := urlrisk.Skeleton(strings.ToLower(strings.TrimSpace(code)))
	if skel == "" {
		return uuid.Nil, false, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	err = conn.QueryRow(ctx,
		"SELECT organization_id FROM protected_entry WHERE kind = 'shortcode' AND status = 'approved' AND skeleton = $1 LIMIT 1",
		skel).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, false, nil
	case err != nil:
		return uuid.Nil, false, fmt.Errorf("failed to look up protected short code: %w", err)
	}
	return owner, true, nil
}

// --- approved-domain brand cache (for the url-risk heuristic) ---

var brandCache struct {
	mu   sync.Mutex
	at   time.Time
	data []urlrisk.Brand
}

const brandTTL = 2 * time.Minute

// ApprovedBrands returns the approved protected domains as url-risk brands, cached briefly.
// Wired into urlrisk.Heuristic.Extra so customer-registered domains are matched like built-ins.
func ApprovedBrands(ctx context.Context) []urlrisk.Brand {
	brandCache.mu.Lock()
	fresh := brandCache.data != nil && time.Since(brandCache.at) < brandTTL
	cached := brandCache.data
	brandCache.mu.Unlock()
	if fresh {
		return cached
	}

	data, err := loadApprovedBrands(ctx)
	if err != nil {
		return cached // serve stale (possibly nil) on error
	}
	brandCache.mu.Lock()
	brandCache.data, brandCache.at = data, time.Now()
	brandCache.mu.Unlock()
	return data
}

func invalidateBrandCache() {
	brandCache.mu.Lock()
	brandCache.data, brandCache.at = nil, time.Time{}
	brandCache.mu.Unlock()
}

func loadApprovedBrands(ctx context.Context) ([]urlrisk.Brand, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, "SELECT value, skeleton FROM protected_entry WHERE kind = 'domain' AND status = 'approved'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []urlrisk.Brand{}
	for rows.Next() {
		var value, skel string
		if err := rows.Scan(&value, &skel); err != nil {
			return nil, err
		}
		out = append(out, urlrisk.Brand{Name: value, Skel: skel, Legit: map[string]bool{value: true}})
	}
	return out, rows.Err()
}

// CountForOrg returns how many protection entries an org has (any status) — for the plan quota.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM protected_entry WHERE organization_id = $1", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count protections for organization %v: %w", orgID, err)
	}
	return n, nil
}
