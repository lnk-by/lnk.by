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
		// Provider proved the user controls this inbox → safe to link to the existing account.
		if err := linkIdentity(ctx, existing.ID, ext); err != nil {
			return nil, err
		}
		if !existing.EmailVerified {
			_ = MarkVerified(ctx, existing.ID)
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

// LinkToAccount attaches a provider identity to an already-authenticated account (explicit linking).
func LinkToAccount(ctx context.Context, customerID uuid.UUID, ext ExternalIdentity) error {
	if other, err := byIdentity(ctx, ext.Provider, ext.Subject); err != nil {
		return err
	} else if other != nil && other.ID != customerID {
		return fmt.Errorf("%w: that %s account is already linked to another user", auth.ErrWeakPassword, ext.Provider)
	}
	return linkIdentity(ctx, customerID, ext)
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
