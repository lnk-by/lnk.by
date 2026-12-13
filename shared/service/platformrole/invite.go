package platformrole

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/sealedcontext"
	"github.com/lnk.by/shared/service/settings"
)

// Superadmin is a current platform superadmin, for the management UI.
type Superadmin struct {
	CustomerID uuid.UUID `json:"customerId"`
	Email      string    `json:"email"`
	Name       string    `json:"name"`
}

const listSuperadminsSQL = `SELECT c.id, c.email, c.name
	FROM platform_role p JOIN customer c ON c.id = p.customer_id
	WHERE p.role = $1 ORDER BY c.email`

// ListSuperadmins returns the current superadmins with their identity.
func ListSuperadmins(ctx context.Context) ([]*Superadmin, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx, listSuperadminsSQL, RoleSuperadmin)
	if err != nil {
		return nil, fmt.Errorf("failed to list superadmins: %w", err)
	}
	defer rows.Close()

	out := []*Superadmin{}
	for rows.Next() {
		var s Superadmin
		if err := rows.Scan(&s.CustomerID, &s.Email, &s.Name); err != nil {
			return nil, err
		}
		out = append(out, &s)
	}
	return out, rows.Err()
}

// GrantByEmail grants superadmin to the existing customer with this email. ErrNotFound if no
// such account exists — use Invite for someone who has not signed up yet.
func GrantByEmail(ctx context.Context, email string) error {
	id, found, err := customerByEmail(ctx, email)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: no account with email %q", service.ErrNotFound, email)
	}
	return Grant(ctx, id)
}

func customerByEmail(ctx context.Context, email string) (id uuid.UUID, found bool, err error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	switch err := conn.QueryRow(ctx, "SELECT id FROM customer WHERE lower(email) = lower($1) AND status = 'active'", email).Scan(&id); {
	case errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, false, nil
	case err != nil:
		return uuid.Nil, false, fmt.Errorf("failed to look up customer: %w", err)
	}
	return id, true, nil
}

// AddResult is the outcome of AddByEmail: "granted" (existing account elevated now), "already"
// (was already a superadmin), or "invited" (no account yet — Token holds the invite).
type AddResult struct {
	Status string `json:"status"`
	Token  string `json:"token,omitempty"`
}

// AddByEmail is the one-call "add a superadmin by email": grant immediately if the account
// exists (or report it is already a superadmin), otherwise mint an invitation to accept.
func AddByEmail(ctx context.Context, createdBy uuid.UUID, email string) (*AddResult, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, fmt.Errorf("%w: email is required", service.ErrValidation)
	}
	id, found, err := customerByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if found {
		roles, err := Roles(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, r := range roles {
			if r == RoleSuperadmin {
				return &AddResult{Status: "already"}, nil
			}
		}
		if err := Grant(ctx, id); err != nil {
			return nil, err
		}
		return &AddResult{Status: "granted"}, nil
	}
	token, err := Invite(ctx, createdBy, email)
	if err != nil {
		return nil, err
	}
	return &AddResult{Status: "invited", Token: token}, nil
}

// Invite mints a superadmin invitation bound to email. The invitee signs up normally, then
// accepts to be elevated. TTL is configurable (settings.KeyInviteTTLSuperadmin).
func Invite(ctx context.Context, createdBy uuid.UUID, email string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return "", fmt.Errorf("%w: email is required", service.ErrValidation)
	}
	ttl := settings.Duration(ctx, settings.KeyInviteTTLSuperadmin)
	return sealedcontext.Mint(ctx, sealedcontext.KindSuperadminInvite, map[string]any{}, &email, nil, &createdBy, ttl, 1)
}

// AcceptInvite consumes a superadmin invitation and grants the role to acceptor, atomically.
// acceptorEmail must match the email-bound invitation (prevents acceptance by anyone else).
func AcceptInvite(ctx context.Context, token string, acceptor uuid.UUID, acceptorEmail string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	sc, err := sealedcontext.ConsumeTx(ctx, tx, token, acceptorEmail)
	if err != nil {
		return err
	}
	if sc.Kind != sealedcontext.KindSuperadminInvite {
		return sealedcontext.ErrNotFound
	}
	if _, err := tx.Exec(ctx, InsertSQL, acceptor, RoleSuperadmin); err != nil {
		return fmt.Errorf("failed to grant superadmin: %w", err)
	}
	return tx.Commit(ctx)
}

// PendingInvite is the superadmin's view of an outstanding superadmin invitation.
type PendingInvite struct {
	Token      string    `json:"token"`
	Email      string    `json:"email"`
	InvitedBy  string    `json:"invitedBy,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	ValidUntil time.Time `json:"validUntil"`
}

// ListPendingInvites returns outstanding superadmin invitations (for the System settings UI).
func ListPendingInvites(ctx context.Context) ([]*PendingInvite, error) {
	scs, err := sealedcontext.ListPending(ctx, sealedcontext.KindSuperadminInvite, nil)
	if err != nil {
		return nil, err
	}
	out := make([]*PendingInvite, 0, len(scs))
	for _, sc := range scs {
		p := &PendingInvite{Token: sc.Token, CreatedAt: sc.CreatedAt, ValidUntil: sc.ValidUntil}
		if sc.Email != nil {
			p.Email = *sc.Email
		}
		if sc.CreatedBy != nil {
			p.InvitedBy = emailByID(ctx, *sc.CreatedBy)
		}
		out = append(out, p)
	}
	return out, nil
}

// CancelInvite revokes an outstanding superadmin invitation.
func CancelInvite(ctx context.Context, token string) error {
	return sealedcontext.Revoke(ctx, token, nil)
}

// DescribeInvite returns the bound email and expiry for a superadmin invite (for the accept
// page). Only superadmin_invite tokens resolve.
func DescribeInvite(ctx context.Context, token string) (email string, expired bool, err error) {
	sc, err := sealedcontext.Get(ctx, token)
	if err != nil {
		return "", false, err
	}
	if sc.Kind != sealedcontext.KindSuperadminInvite {
		return "", false, sealedcontext.ErrNotFound
	}
	if sc.Email != nil {
		email = *sc.Email
	}
	return email, sc.Expired(), nil
}

func emailByID(ctx context.Context, id uuid.UUID) string {
	conn, err := db.Get(ctx)
	if err != nil {
		return ""
	}
	defer conn.Release()
	var e string
	_ = conn.QueryRow(ctx, "SELECT email FROM customer WHERE id = $1", id).Scan(&e)
	return e
}
