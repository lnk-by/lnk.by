package shorturl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/landingpage"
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
// password), version and custom password page (nil for the built-in form: none chosen, or the chosen
// page is gone, inactive, no longer a Password page or — defensively — in another org). Unscoped — used
// by the public redirect path once the link is known to be protected.
func PasswordLock(ctx context.Context, key string) (linkpassword.Lock, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return linkpassword.Lock{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var (
		l        linkpassword.Lock
		pageID   *uuid.UUID
		remember *int
		name     *string
		cfg      landingpage.Config
	)
	err = conn.QueryRow(ctx, `
		SELECT COALESCE(s.password_hash, ''), s.password_version, s.password_remember_seconds, p.id, p.name, COALESCE(p.config, '{}'::jsonb)
		FROM shorturl s
		LEFT JOIN landingpage p ON p.id = s.password_page_id AND p.status = 'active' AND p.template = $2
			AND p.organization_id IS NOT DISTINCT FROM s.organization_id
		WHERE s.key = $1 AND s.status = 'active'`, key, landingpage.PasswordTemplate).
		Scan(&l.Hash, &l.Version, &remember, &pageID, &name, &cfg)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, fmt.Errorf("%w: short URL %s", service.ErrNotFound, key)
	}
	if err != nil {
		return l, fmt.Errorf("failed to read the password of %q: %w", key, err)
	}
	if remember != nil {
		d := time.Duration(*remember) * time.Second
		l.Remember = &d
	}
	if pageID != nil {
		l.Page = &landingpage.LandingPage{ID: *pageID, Template: landingpage.PasswordTemplate, Configuration: cfg}
		if name != nil {
			l.Page.Name = *name
		}
	}
	return l, nil
}

// PageRef is a write-optional reference to a landing page in a JSON body: an omitted field leaves the
// stored value unchanged (Set false), null clears it, a UUID sets it. It reads and writes as a plain
// nullable UUID.
type PageRef struct {
	ID  *uuid.UUID
	Set bool
}

// UnmarshalJSON is called for null too (encoding/json does so for Unmarshalers), so null counts as set.
func (r *PageRef) UnmarshalJSON(b []byte) error {
	r.Set = true
	if string(b) == "null" {
		r.ID = nil
		return nil
	}
	var id uuid.UUID
	if err := json.Unmarshal(b, &id); err != nil {
		return fmt.Errorf("passwordPageId: %w", err)
	}
	if id == uuid.Nil {
		r.ID = nil // an all-zero id means "none" too
		return nil
	}
	r.ID = &id
	return nil
}

func (r PageRef) MarshalJSON() ([]byte, error) {
	if r.ID == nil {
		return []byte("null"), nil
	}
	return json.Marshal(r.ID)
}

// param is the SQL parameter of the reference: NULL = unchanged, an empty string = none, otherwise the id.
func (r PageRef) param() *string {
	if !r.Set && r.ID == nil {
		return nil
	}
	s := ""
	if r.ID != nil {
		s = r.ID.String()
	}
	return &s
}

// SecondsRef is a write-optional number of seconds in a JSON body, like PageRef: an omitted field leaves
// the stored value unchanged (Set false), null resets it to the default, a whole number sets it. It
// reads and writes as a plain nullable number.
type SecondsRef struct {
	Secs *int
	Set  bool
}

// UnmarshalJSON is called for null too (encoding/json does so for Unmarshalers), so null counts as set.
func (r *SecondsRef) UnmarshalJSON(b []byte) error {
	r.Set = true
	if string(b) == "null" {
		r.Secs = nil
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("%w: passwordRememberSeconds must be a whole number of seconds", service.ErrValidation)
	}
	r.Secs = &n
	return nil
}

func (r SecondsRef) MarshalJSON() ([]byte, error) {
	if r.Secs == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*r.Secs)
}

// validate bounds the unlock duration to 0 (ask every time) .. linkpassword.MaxRemember.
func (r SecondsRef) validate() error {
	if r.Secs != nil && (*r.Secs < 0 || *r.Secs > int(linkpassword.MaxRemember.Seconds())) {
		return fmt.Errorf("%w: passwordRememberSeconds must be between 0 (ask every time) and %d (365 days)",
			service.ErrValidation, int(linkpassword.MaxRemember.Seconds()))
	}
	return nil
}

// param is the SQL parameter: NULL = unchanged, an empty string = the default, otherwise the seconds.
func (r SecondsRef) param() *string {
	if !r.Set && r.Secs == nil {
		return nil
	}
	s := ""
	if r.Secs != nil {
		s = strconv.Itoa(*r.Secs)
	}
	return &s
}

// ValidatePasswordPage ensures a link's chosen password page exists, is active, belongs to the link's
// organization and is a Password page. Any mismatch is a validation error (400): a link without an
// organization can't have one, and a page of another org is reported as missing (no existence leak).
func ValidatePasswordPage(ctx context.Context, pageID uuid.UUID, orgID *uuid.UUID) error {
	if orgID == nil {
		return fmt.Errorf("%w: a password page needs an organization", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var template string
	err = conn.QueryRow(ctx, "SELECT template FROM landingpage WHERE id = $1 AND status = 'active' AND organization_id = $2", pageID, *orgID).Scan(&template)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: password page %v not found", service.ErrValidation, pageID)
	}
	if err != nil {
		return fmt.Errorf("failed to verify password page %v: %w", pageID, err)
	}
	if template != landingpage.PasswordTemplate {
		return fmt.Errorf("%w: page %v is not a password page", service.ErrValidation, pageID)
	}
	return nil
}

const passwordTemplate = landingpage.PasswordTemplate
