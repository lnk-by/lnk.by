// Package localauth is the self-contained email+password identity provider used when
// AUTH_MODE=local: sign up (create account + hash password), log in (verify password), and the
// password-reset / email-verify state transitions. It orchestrates the customer + tenant layers; the
// HTTP layer turns a successful result into a session token. See docs/AUTH.md.
package localauth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/tenant"
	"github.com/lnk.by/shared/utils"
)

var (
	// ErrEmailTaken means a live account already uses this email.
	ErrEmailTaken = errors.New("email already registered")
	// ErrInvalidLogin is the generic, enumeration-safe login failure (unknown email OR bad password).
	ErrInvalidLogin = errors.New("invalid email or password")
)

// dummyHash lets Login spend bcrypt time even for unknown emails, so response timing doesn't leak
// whether an account exists.
var dummyHash, _ = auth.HashPassword("timing-equalizer-placeholder")

// Account is a local-auth view of a customer.
type Account struct {
	ID             uuid.UUID
	Email          string
	Name           string
	Status         utils.Status
	EmailVerified  bool
	PasswordAnchor string // pw_changed_at::text ("" if never set) — reset-token signing material
}

const selectCols = `id, email, name, status, email_verified, COALESCE(pw_changed_at::text, ''), COALESCE(password_hash, '')`

func scanAccount(row pgx.Row) (*Account, string, error) {
	var a Account
	var hash string
	if err := row.Scan(&a.ID, &a.Email, &a.Name, &a.Status, &a.EmailVerified, &a.PasswordAnchor, &hash); err != nil {
		return nil, "", err
	}
	return &a, hash, nil
}

// liveByEmail returns the live (non-cancelled/deleted) account for an email, preferring the active row.
func liveByEmail(ctx context.Context, email string) (*Account, string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, "", err
	}
	defer conn.Release()
	row := conn.QueryRow(ctx,
		"SELECT "+selectCols+" FROM customer WHERE lower(email) = lower($1) AND status NOT IN ('cancelled','deleted') ORDER BY (status='active') DESC LIMIT 1",
		email)
	a, hash, err := scanAccount(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	return a, hash, err
}

// ByID returns an account by id (any status).
func ByID(ctx context.Context, id uuid.UUID) (*Account, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	a, _, err := scanAccount(conn.QueryRow(ctx, "SELECT "+selectCols+" FROM customer WHERE id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// ByEmail returns the live account for an email ("" account, nil error if none).
func ByEmail(ctx context.Context, email string) (*Account, error) {
	a, _, err := liveByEmail(ctx, email)
	return a, err
}

// SignUp validates and creates a new local account (customer + default org + entitlements via the
// tenant transaction), setting its password and verified flag. ErrEmailTaken if a live account
// already uses the email; ErrWeakPassword if the password fails policy.
func SignUp(ctx context.Context, email, name, password string, verified bool) (*Account, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil, fmt.Errorf("%w: email is required", auth.ErrWeakPassword)
	}
	if err := auth.ValidatePassword(password); err != nil {
		return nil, err
	}
	existing, err := ByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, ErrEmailTaken
	}
	if name == "" {
		name = email[:strings.IndexByte(email+"@", '@')]
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}

	created, err := tenant.RegisterCustomer(ctx, email, name, auth.IsSuperadminEmail(email))
	if err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx,
		"UPDATE customer SET password_hash = $2, email_verified = $3, pw_changed_at = now() WHERE id = $1",
		created.ID, hash, verified); err != nil {
		return nil, fmt.Errorf("failed to set password: %w", err)
	}
	return ByID(ctx, created.ID)
}

// Login verifies an email+password and returns the account on success. It runs a bcrypt compare even
// for unknown emails (timing) and returns the same ErrInvalidLogin for unknown-email and bad-password.
// Status/verification are NOT gated here — the caller decides what to do with a blocked/unverified
// account.
func Login(ctx context.Context, email, password string) (*Account, error) {
	a, hash, err := liveByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if a == nil || hash == "" {
		auth.CheckPassword(dummyHash, password) // equalize timing
		return nil, ErrInvalidLogin
	}
	if !auth.CheckPassword(hash, password) {
		return nil, ErrInvalidLogin
	}
	return a, nil
}

// SetPassword hashes and stores a new password and bumps pw_changed_at — which invalidates every
// outstanding reset token for the account.
func SetPassword(ctx context.Context, id uuid.UUID, password string) error {
	if err := auth.ValidatePassword(password); err != nil {
		return err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	return exec(ctx, "UPDATE customer SET password_hash = $2, pw_changed_at = now() WHERE id = $1", id, hash)
}

// MarkVerified flips email_verified true.
func MarkVerified(ctx context.Context, id uuid.UUID) error {
	return exec(ctx, "UPDATE customer SET email_verified = true WHERE id = $1", id)
}

func exec(ctx context.Context, sql string, args ...any) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, sql, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}
