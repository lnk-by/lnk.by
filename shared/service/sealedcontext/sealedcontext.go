// Package sealedcontext maps an opaque token to server-trusted parameters. The token
// is public; the parameters (payload) are read and applied ONLY server-side and are
// never placed in a URL the browser navigates to — so a sealed context must never be
// served from the public redirect route. It reuses the short-URL token generator and
// the expiry / single-use idea, but is a distinct type so that guarantee is structural.
//
// The org invitation (package invitation) is its first instance.
package sealedcontext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Sealed-context kinds.
const (
	// KindOrgInvite backs organization invitations.
	KindOrgInvite = "org_invite"
	// KindSuperadminInvite backs platform-superadmin invitations (accept → grant superadmin).
	KindSuperadminInvite = "superadmin_invite"
)

// Sentinels wrap the domain errors so transports map them to HTTP statuses:
// not found -> 404, expired/used -> 409, email mismatch -> 400.
var (
	ErrNotFound      = fmt.Errorf("%w: sealed context not found", service.ErrNotFound)
	ErrExpired       = fmt.Errorf("%w: sealed context expired or already used", service.ErrConflict)
	ErrEmailMismatch = fmt.Errorf("%w: this invitation is for a different email", service.ErrValidation)
)

type SealedContext struct {
	Token          string
	Kind           string
	Payload        map[string]any
	Email          *string
	OrganizationID *uuid.UUID
	CreatedBy      *uuid.UUID
	ValidUntil     time.Time
	MaxUses        int
	UsedCount      int
	AcceptedAt     *time.Time
	CreatedAt      time.Time
}

// Expired reports whether the context can no longer be consumed.
func (s *SealedContext) Expired() bool {
	return time.Now().After(s.ValidUntil) || s.UsedCount >= s.MaxUses
}

var generator *service.Generator

func init() {
	var err error
	generator, err = service.NewDefaultGenerator()
	if err != nil {
		slog.Error("failed to initialize sealed-context token generator", "error", err)
		os.Exit(1)
	}
}

const insertSQL = `INSERT INTO sealed_context (token, kind, payload, email, organization_id, created_by, valid_until, max_uses)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`

const selectCols = `token, kind, payload, email, organization_id, created_by, valid_until, max_uses, used_count, accepted_at, created_at`

const getSQL = `SELECT ` + selectCols + ` FROM sealed_context WHERE token = $1`

// consumeSQL is the atomic gate: the WHERE clause enforces expiry and single/limited
// use, so two concurrent consumers cannot both succeed (the row lock serialises them).
const consumeSQL = `UPDATE sealed_context
	SET used_count = used_count + 1, accepted_at = now()
	WHERE token = $1 AND now() < valid_until AND used_count < max_uses
	RETURNING ` + selectCols

// Mint creates a sealed context and returns its opaque token. payload holds the
// server-trusted parameters; a non-nil email binds acceptance to that address.
func Mint(ctx context.Context, kind string, payload map[string]any, email *string, orgID, createdBy *uuid.UUID, ttl time.Duration, maxUses int) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("%w: failed to marshal sealed payload: %w", service.ErrInvalidInput, err)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	token := generator.NextBase62ID()
	if _, err := conn.Exec(ctx, insertSQL, token, kind, string(data), email, orgID, createdBy, time.Now().Add(ttl), maxUses); err != nil {
		return "", fmt.Errorf("failed to insert sealed context: %w", err)
	}
	return token, nil
}

// Get reads a sealed context without consuming it (for display and diagnostics).
func Get(ctx context.Context, token string) (*SealedContext, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	sc, err := scan(conn.QueryRow(ctx, getSQL, token))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sc, err
}

// ConsumeTx validates and consumes a sealed context within the caller's transaction,
// returning its payload for the caller to act on atomically. email is the accepting
// user's address; if the context is email-bound it must match (checked before the
// consume so a mismatch does not burn a use).
func ConsumeTx(ctx context.Context, tx pgx.Tx, token, email string) (*SealedContext, error) {
	sc, err := scan(tx.QueryRow(ctx, getSQL, token))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, err
	}
	if sc.Email != nil && *sc.Email != "" && !strings.EqualFold(*sc.Email, email) {
		return nil, ErrEmailMismatch
	}

	consumed, err := scan(tx.QueryRow(ctx, consumeSQL, token))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrExpired // expired, exhausted, or lost a concurrent race
	}
	return consumed, err
}

func scan(row pgx.Row) (*SealedContext, error) {
	var s SealedContext
	var payload []byte
	if err := row.Scan(&s.Token, &s.Kind, &payload, &s.Email, &s.OrganizationID, &s.CreatedBy, &s.ValidUntil, &s.MaxUses, &s.UsedCount, &s.AcceptedAt, &s.CreatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(payload, &s.Payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal sealed payload: %w", err)
	}
	return &s, nil
}

const listPendingSQL = `SELECT ` + selectCols + ` FROM sealed_context
	WHERE kind = $1 AND now() < valid_until AND used_count < max_uses
	AND ($2::uuid IS NULL OR organization_id = $2)
	ORDER BY created_at DESC`

// ListPending returns the un-expired, un-consumed contexts of a kind, optionally scoped to an
// org (nil = unscoped / all orgs). Powers the "see pending invitations" views.
func ListPending(ctx context.Context, kind string, orgID *uuid.UUID) ([]*SealedContext, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, listPendingSQL, kind, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list sealed contexts: %w", err)
	}
	defer rows.Close()

	out := []*SealedContext{}
	for rows.Next() {
		sc, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

const revokeSQL = `DELETE FROM sealed_context WHERE token = $1 AND ($2::uuid IS NULL OR organization_id = $2)`

// Revoke deletes a sealed context by token, optionally scoped to an org (nil = any). A missing
// row yields ErrNotFound — so an admin can only cancel contexts in scope.
func Revoke(ctx context.Context, token string, orgScope *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, revokeSQL, token, orgScope)
	if err != nil {
		return fmt.Errorf("failed to revoke sealed context: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
