package customer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/referral"
	"github.com/lnk.by/shared/utils"
)

// AdminUser is the superadmin moderation view of an account: identity + status + moderation note +
// the running flagged-attempt count.
type AdminUser struct {
	ID              uuid.UUID    `json:"id"`
	Email           string       `json:"email"`
	Name            string       `json:"name"`
	Status          utils.Status `json:"status"`
	StatusNote      string       `json:"statusNote"`
	BlockedAttempts int          `json:"blockedAttempts"`
	CreatedAt       time.Time    `json:"createdAt"`
}

// ListForAdmin returns accounts for the superadmin Users screen, optionally filtered by status,
// newest first.
func ListForAdmin(ctx context.Context, status string) ([]AdminUser, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx,
		"SELECT id, email, name, status, status_note, blocked_attempts, created_at FROM customer WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC LIMIT 1000",
		status)
	if err != nil {
		return nil, fmt.Errorf("failed to list users: %w", err)
	}
	defer rows.Close()
	out := []AdminUser{}
	for rows.Next() {
		var u AdminUser
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.Status, &u.StatusNote, &u.BlockedAttempts, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan user: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// StatusOf returns a customer's status + moderation note. An empty status means no such row (the
// caller treats that as not-blocked — e.g. a Cognito user before /me self-heals the row).
func StatusOf(ctx context.Context, id uuid.UUID) (utils.Status, string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var status utils.Status
	var note string
	switch err := conn.QueryRow(ctx, "SELECT status, status_note FROM customer WHERE id = $1", id).Scan(&status, &note); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", "", nil
	case err != nil:
		return "", "", fmt.Errorf("failed to read customer status: %w", err)
	}
	return status, note, nil
}

// SetStatus sets a customer's status + moderation note (superadmin or auto-moderation). Soft — no
// rows are deleted, so a blocked user's short links keep working.
func SetStatus(ctx context.Context, id uuid.UUID, status utils.Status, note string) error {
	if !utils.ValidStatus(status) {
		return fmt.Errorf("%w: invalid status %q", service.ErrValidation, status)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE customer SET status = $2, status_note = $3 WHERE id = $1", id, status, note)
	if err != nil {
		return fmt.Errorf("failed to set customer status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: customer %v", service.ErrNotFound, id)
	}
	if status != utils.StatusActive {
		// a blocked or deleted invitee's referral is revoked (docs/REFERRALS.md, "Abuse")
		if err := referral.OnInviteeBlocked(ctx, id, time.Now()); err != nil {
			slog.Warn("failed to revoke the referral of a blocked user", "customer", id, "error", err)
		}
	}
	return nil
}

// BumpBlocked increments a customer's running count of flagged URL-creation attempts and returns
// the new total — used to decide auto-block against the maxBlockedAttempts entitlement.
func BumpBlocked(ctx context.Context, id uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "UPDATE customer SET blocked_attempts = blocked_attempts + 1 WHERE id = $1 RETURNING blocked_attempts", id).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to bump blocked attempts: %w", err)
	}
	return n, nil
}

type Customer struct {
	ID     uuid.UUID    `json:"id"`
	Email  string       `json:"email"`
	Name   string       `json:"name"`
	Status utils.Status `json:"status"`
	service.Timestamps
}

func (c *Customer) FieldsPtrs() []any {
	return []any{&c.ID, &c.Email, &c.Name, &c.Status, &c.CreatedAt, &c.UpdatedAt}
}

func (c *Customer) FieldsVals() []any {
	return []any{c.ID, c.Email, c.Name, c.Status}
}

func (c *Customer) ParseID(idString string) (uuid.UUID, error) {
	return uuid.FromString(idString)
}

func (c *Customer) WithID(id uuid.UUID) {
	c.ID = id
}

func (c *Customer) Validate() error {
	switch {
	case c.Name == "":
		return service.ErrNameRequired
	case c.ID != uuid.Nil:
		return service.ErrIDManagedByServer
	case c.Email == "":
		return errors.New("email is required")
	default:
		return nil
	}
}

func (c *Customer) Generate() {
	c.ID = service.UUID()

	if c.Status == "" {
		c.Status = utils.StatusActive
	}
}

// A customer is a user; it is scoped to itself. The ($N::uuid IS NULL OR id = $N)
// clause means non-superadmins act only on their own record (callers bind the
// principal id); superadmin binds nil and acts across all customers.
var (
	CreateSQL   service.CreateSQL[*Customer]   = "INSERT INTO customer (id, email, name, status) VALUES ($1, $2, $3, $4)" + service.ReturningTimestamps
	RetrieveSQL service.RetrieveSQL[*Customer] = "SELECT id, email, name, status, created_at, updated_at FROM customer WHERE id = $1 AND status='active' AND ($2::uuid IS NULL OR id = $2)"
	UpdateSQL   service.UpdateSQL[*Customer]   = "UPDATE customer SET email = $2, name = $3, status = $4 WHERE id = $1 AND ($5::uuid IS NULL OR id = $5)" + service.ReturningTimestamps
	DeleteSQL   service.DeleteSQL[*Customer]   = "DELETE FROM customer WHERE id = $1 AND ($2::uuid IS NULL OR id = $2)"
	ListSQL     service.ListSQL[*Customer]     = "SELECT id, email, name, status, created_at, updated_at FROM customer WHERE status = 'active' AND ($1::uuid IS NULL OR id = $1) OFFSET $2 LIMIT $3"
)

// ReactivateTx turns a blocked account active again inside the caller's transaction (an approved appeal,
// docs/REQUESTS.md) and resets its flagged-attempt counter, so the next flagged URL doesn't re-block it at
// once. ErrNotFound when the account isn't blocked.
func ReactivateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, "UPDATE customer SET status = $2, status_note = '', blocked_attempts = 0 WHERE id = $1 AND status = $3",
		id, utils.StatusActive, utils.StatusBlocked)
	if err != nil {
		return fmt.Errorf("failed to reactivate the account: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: blocked account %v", service.ErrNotFound, id)
	}
	return nil
}
