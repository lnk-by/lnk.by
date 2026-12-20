package shorturl

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/linkpassword"
)

var errNoOrgPassword = fmt.Errorf("%w: password-protected links need an organization", service.ErrForbidden)

func passwordAllowed(ent entitlement.Entitlements) error {
	if !ent.LinkPasswords {
		return fmt.Errorf("%w: password-protected links are not available on plan %d", service.ErrForbidden, ent.Plan)
	}
	return nil
}

// CheckPasswordAllowed enforces the plan switch link_passwords for setting or changing a link's
// password in the given org (an update; create is checked by CreateShortURL). Removing a password is
// never gated, and links protected before a downgrade stay protected.
func CheckPasswordAllowed(ctx context.Context, orgID *uuid.UUID) error {
	if orgID == nil {
		return errNoOrgPassword
	}
	ent, err := entitlement.ForOrg(ctx, *orgID)
	if err != nil {
		return err
	}
	return passwordAllowed(ent)
}

// PasswordLock returns the password state of an active link: its bcrypt hash ("" when it has no
// password) and version. Unscoped — used by the public redirect path once the link is known to be
// protected.
func PasswordLock(ctx context.Context, key string) (linkpassword.Lock, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return linkpassword.Lock{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var l linkpassword.Lock
	err = conn.QueryRow(ctx, "SELECT COALESCE(password_hash, ''), password_version FROM shorturl WHERE key = $1 AND status = 'active'", key).
		Scan(&l.Hash, &l.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, fmt.Errorf("%w: short URL %s", service.ErrNotFound, key)
	}
	if err != nil {
		return l, fmt.Errorf("failed to read the password of %q: %w", key, err)
	}
	return l, nil
}
