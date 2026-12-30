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
)

// ErrLinkRequired means a social login's email already belongs to an account but the provider did not
// prove the user owns that email — so we won't auto-link. The user must sign in and link explicitly.
var ErrLinkRequired = errors.New("email already registered; sign in and link this provider from settings")

// ExternalIdentity is what a provider's userinfo yields after the OAuth exchange.
type ExternalIdentity struct {
	Provider      string
	Subject       string // provider's stable user id
	Email         string
	EmailVerified bool
	Name          string
}

// ResolveOAuth maps an external identity to a local account, creating or linking as needed, and
// returns the account to log in. Rules (see docs/AUTH.md):
//  1. known (provider, subject) → that account.
//  2. provider-verified email matching a live account → link + mark verified.
//  3. provider-verified email, no account → create a passwordless account.
//  4. provider did NOT verify the email, and it's already in use → ErrLinkRequired.
//  5. otherwise → create a passwordless (unverified) account.
func ResolveOAuth(ctx context.Context, ext ExternalIdentity) (*Account, error) {
	if ext.Subject == "" || ext.Provider == "" {
		return nil, fmt.Errorf("%w: provider did not return an identity", auth.ErrWeakPassword)
	}
	if acc, err := byIdentity(ctx, ext.Provider, ext.Subject); err != nil || acc != nil {
		return acc, err
	}

	existing, err := ByEmail(ctx, ext.Email)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if !ext.EmailVerified {
			return nil, ErrLinkRequired
		}
		// Provider proved the user controls this inbox → safe to link to the existing account. An
		// unverified one is claimed first: whoever made it never proved the inbox (claimUnverified).
		if !existing.EmailVerified {
			if err := claimUnverified(ctx, existing.ID); err != nil {
				return nil, err
			}
		}
		if err := linkIdentity(ctx, existing.ID, ext); err != nil {
			return nil, err
		}
		return ByID(ctx, existing.ID)
	}

	// New account, no password (they'll use the provider; a password can be set later via reset).
	name := ext.Name
	if name == "" && ext.Email != "" {
		name = ext.Email[:strings.IndexByte(ext.Email+"@", '@')]
	}
	created, err := tenant.RegisterCustomer(ctx, ext.Email, name, auth.IsSuperadminEmail(ext.Email))
	if err != nil {
		return nil, err
	}
	if ext.EmailVerified {
		_ = MarkVerified(ctx, created.ID)
	}
	if err := linkIdentity(ctx, created.ID, ext); err != nil {
		return nil, err
	}
	return ByID(ctx, created.ID)
}

// ResolveEmailLogin find-or-creates a verified, passwordless account for an email that just proved
// control of its inbox via a one-time code — the passwordless-login counterpart to ResolveOAuth. A new
// account is created like a social sign-up (no password; a password can be set later via reset).
func ResolveEmailLogin(ctx context.Context, email string) (*Account, error) {
	email = strings.TrimSpace(email)
	existing, err := ByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if !existing.EmailVerified {
			if err := claimUnverified(ctx, existing.ID); err != nil {
				return nil, err
			}
		}
		return ByID(ctx, existing.ID)
	}
	name := email
	if i := strings.IndexByte(email, '@'); i > 0 {
		name = email[:i]
	}
	created, err := tenant.RegisterCustomer(ctx, email, name, auth.IsSuperadminEmail(email))
	if err != nil {
		return nil, err
	}
	_ = MarkVerified(ctx, created.ID)
	return ByID(ctx, created.ID)
}

// claimUnverified hands an unverified account to the person who just proved they own its email (a
// provider-verified social login, or a one-time code), and marks it verified.
//
// Anyone can sign up with someone else's address; the account then waits unverified. What was attached
// to it before the owner proved the inbox is the signer-up's, not the owner's, so it goes: the password
// (and with pw_changed_at, every reset link issued for it) and any social logins linked to it (rule 5
// of ResolveOAuth links a provider that didn't verify the email). Otherwise whoever pre-registered the
// address would still sign in to the account the real owner now uses. The owner can set a password
// with a reset.
func claimUnverified(ctx context.Context, id uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx,
		`UPDATE customer SET email_verified = true, password_hash = NULL, pw_changed_at = now()
		 WHERE id = $1 AND NOT email_verified`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil // verified meanwhile (a concurrent claim): nothing left to take over
	}
	if _, err := tx.Exec(ctx, "DELETE FROM auth_identity WHERE customer_id = $1", id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// LinkToAccount attaches a provider identity to an already-authenticated account (explicit linking).
func LinkToAccount(ctx context.Context, customerID uuid.UUID, ext ExternalIdentity) error {
	if other, err := byIdentity(ctx, ext.Provider, ext.Subject); err != nil {
		return err
	} else if other != nil && other.ID != customerID {
		return fmt.Errorf("%w: that %s account is already linked to another user", auth.ErrWeakPassword, ext.Provider)
	}
	return linkIdentity(ctx, customerID, ext)
}

// LinkedIdentity is a social provider attached to an account.
type LinkedIdentity struct {
	Provider string `json:"provider"`
	Email    string `json:"email"`
}

// ListIdentities returns the providers linked to a customer.
func ListIdentities(ctx context.Context, customerID uuid.UUID) ([]LinkedIdentity, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT provider, email FROM auth_identity WHERE customer_id = $1 ORDER BY provider", customerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LinkedIdentity{}
	for rows.Next() {
		var li LinkedIdentity
		if err := rows.Scan(&li.Provider, &li.Email); err != nil {
			return nil, err
		}
		out = append(out, li)
	}
	return out, rows.Err()
}

// Unlink detaches a provider from a customer. Refuses to remove the user's only sign-in method (no
// password and this is their last identity), so they can't lock themselves out.
func Unlink(ctx context.Context, customerID uuid.UUID, provider string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var hasPassword bool
	var identityCount int
	if err := conn.QueryRow(ctx,
		"SELECT password_hash IS NOT NULL, (SELECT count(*) FROM auth_identity WHERE customer_id = $1) FROM customer WHERE id = $1",
		customerID).Scan(&hasPassword, &identityCount); err != nil {
		return err
	}
	if !hasPassword && identityCount <= 1 {
		return fmt.Errorf("%w: can't remove your only sign-in method — set a password first", auth.ErrWeakPassword)
	}
	_, err = conn.Exec(ctx, "DELETE FROM auth_identity WHERE customer_id = $1 AND provider = $2", customerID, provider)
	return err
}

func byIdentity(ctx context.Context, provider, subject string) (*Account, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	var id uuid.UUID
	err = conn.QueryRow(ctx, "SELECT customer_id FROM auth_identity WHERE provider = $1 AND subject = $2", provider, subject).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ByID(ctx, id)
}

func linkIdentity(ctx context.Context, customerID uuid.UUID, ext ExternalIdentity) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx,
		`INSERT INTO auth_identity (customer_id, provider, subject, email) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (provider, subject) DO UPDATE SET email = $4`,
		customerID, ext.Provider, ext.Subject, ext.Email)
	return err
}
