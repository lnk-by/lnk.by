// Package settings is the operator-editable platform configuration store. Each known setting
// has a catalog entry (label, kind, env fallback, default); the effective value is the DB
// override if present, else the env var, else the catalog default. Writes are validated against
// the catalog, so unknown keys are rejected. Secret settings (API keys) are postponed and stay
// env-only — none are in the catalog yet.
package settings

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Kind tells the admin UI how to render and validate a setting.
type Kind string

const (
	KindString   Kind = "string"
	KindDuration Kind = "duration"
	KindBool     Kind = "bool"
	KindEmail    Kind = "email"
)

// Setting keys (also the DB primary keys).
const (
	KeyInviteTTLOrg        = "invite.ttl.org"
	KeyInviteTTLSuperadmin = "invite.ttl.superadmin"
	KeySupportEmail        = "support.email"
	KeyURLScreening        = "url.screening"
	KeyShortURLBase        = "shorturl.base"
)

// Def describes a known setting.
type Def struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    Kind   `json:"kind"`
	Secret  bool   `json:"secret"`
	EnvKey  string `json:"-"`
	Default string `json:"default"`
	Help    string `json:"help,omitempty"`
}

// Catalog is the fixed set of editable settings.
var Catalog = []Def{
	{Key: KeyInviteTTLOrg, Label: "Organization invitation lifetime", Kind: KindDuration, EnvKey: "INVITE_TTL_ORG", Default: "168h", Help: "How long an organization invite link stays valid (e.g. 168h = 7 days)."},
	{Key: KeyInviteTTLSuperadmin, Label: "Superadmin invitation lifetime", Kind: KindDuration, EnvKey: "INVITE_TTL_SUPERADMIN", Default: "12h", Help: "How long a superadmin invite link stays valid."},
	{Key: KeySupportEmail, Label: "Support / appeal email", Kind: KindEmail, EnvKey: "SUPPORT_EMAIL", Default: "support@lnk.by", Help: "Shown to users when a link is auto-blocked, for appeals."},
	{Key: KeyURLScreening, Label: "URL screening", Kind: KindBool, EnvKey: "URL_SCREENING", Default: "on", Help: "Phishing/malware screening of target URLs at create time."},
	{Key: KeyShortURLBase, Label: "Short-URL base domain", Kind: KindString, EnvKey: "SHORT_URL_BASE", Default: "", Help: "The domain shown in short links, e.g. lnk.by."},
}

func defFor(key string) (Def, bool) {
	for _, d := range Catalog {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

// stored returns the raw DB override for key (not the env/default fallback).
func stored(ctx context.Context, key string) (value string, updatedAt time.Time, found bool, err error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	switch err := conn.QueryRow(ctx, "SELECT value, updated_at FROM platform_setting WHERE key = $1", key).Scan(&value, &updatedAt); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", time.Time{}, false, nil
	case err != nil:
		return "", time.Time{}, false, fmt.Errorf("failed to read setting %q: %w", key, err)
	}
	return value, updatedAt, true, nil
}

// Value returns the effective value for key: DB override, else env var, else catalog default.
// Fail-soft: a DB error degrades to the env/default so configuration never takes the app down.
func Value(ctx context.Context, key string) string {
	d, ok := defFor(key)
	if !ok {
		return ""
	}
	if v, _, found, err := stored(ctx, key); err == nil && found {
		return v
	}
	if d.EnvKey != "" {
		if v := os.Getenv(d.EnvKey); v != "" {
			return v
		}
	}
	return d.Default
}

// Duration returns the effective value parsed as a Go duration, falling back to the default.
func Duration(ctx context.Context, key string) time.Duration {
	if dur, err := time.ParseDuration(Value(ctx, key)); err == nil {
		return dur
	}
	d, _ := defFor(key)
	dur, _ := time.ParseDuration(d.Default)
	return dur
}

// Bool returns the effective value as a boolean ("on"/"true"/"1" are true).
func Bool(ctx context.Context, key string) bool {
	switch strings.ToLower(strings.TrimSpace(Value(ctx, key))) {
	case "on", "true", "1", "yes":
		return true
	default:
		return false
	}
}

func validate(d Def, value string) error {
	switch d.Kind {
	case KindDuration:
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("%w: %q is not a valid duration (e.g. 12h, 168h)", service.ErrValidation, value)
		}
	case KindBool:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "on", "off", "true", "false", "1", "0", "yes", "no":
		default:
			return fmt.Errorf("%w: expected on/off", service.ErrValidation)
		}
	case KindEmail:
		if _, err := mail.ParseAddress(value); err != nil {
			return fmt.Errorf("%w: %q is not a valid email", service.ErrValidation, value)
		}
	}
	return nil
}

// Set upserts a setting after validating it against the catalog (unknown keys rejected).
func Set(ctx context.Context, key, value string, updatedBy uuid.UUID) error {
	d, ok := defFor(key)
	if !ok {
		return fmt.Errorf("%w: unknown setting %q", service.ErrValidation, key)
	}
	if err := validate(d, value); err != nil {
		return err
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	// Store NULL rather than the zero UUID when the updater is unknown (satisfies the FK).
	var by any
	if updatedBy != uuid.Nil {
		by = updatedBy
	}
	_, err = conn.Exec(ctx,
		`INSERT INTO platform_setting (key, value, is_secret, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, now())
		 ON CONFLICT (key) DO UPDATE SET value = $2, updated_by = $4, updated_at = now()`,
		key, value, d.Secret, by)
	if err != nil {
		return fmt.Errorf("failed to save setting %q: %w", key, err)
	}
	return nil
}

// Item is a catalog entry plus its current effective value, for the admin UI. A secret value is
// masked to a fingerprint and never returned in full.
type Item struct {
	Def
	Value     string     `json:"value"`
	Source    string     `json:"source"` // "db" | "env" | "default"
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// List returns every catalog setting with its effective value and source (secrets masked).
func List(ctx context.Context) ([]Item, error) {
	out := make([]Item, 0, len(Catalog))
	for _, d := range Catalog {
		it := Item{Def: d, Source: "default", Value: d.Default}
		if v, at, found, err := stored(ctx, d.Key); err != nil {
			return nil, err
		} else if found {
			it.Value, it.Source = v, "db"
			t := at
			it.UpdatedAt = &t
		} else if d.EnvKey != "" && os.Getenv(d.EnvKey) != "" {
			it.Value, it.Source = os.Getenv(d.EnvKey), "env"
		}
		if d.Secret {
			it.Value = mask(it.Value)
		}
		out = append(out, it)
	}
	return out, nil
}

// mask reduces a secret to a short fingerprint (last 4 chars) — never the full value.
func mask(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "••••"
	}
	return "••" + s[len(s)-4:]
}
