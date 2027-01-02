package conversion

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Publishable keys let lnkby.js report conversions from the customer's pages. A key is public (it sits in the
// page's HTML), works only from the origins listed on it, and records only unverified conversions; it can be
// rotated (the old key keeps working for RotationGrace) or revoked at once.

// KeyPrefix starts every publishable key.
const KeyPrefix = "lnkpk_"

// Limits on keys.
const (
	keyRandomLen   = 24
	MaxKeysPerOrg  = 10            // active keys; a rotated key in its grace period doesn't count
	maxGraceKeys   = MaxKeysPerOrg // rotated keys still in their grace period, so repeated rotation can't pile them up
	MaxOrigins     = 20
	maxKeyNameLen  = 128
	maxOriginLen   = 255
	RotationGrace  = 24 * time.Hour
	lastUsedCoarse = time.Minute
)

// Key is a publishable key as the settings page lists it.
type Key struct {
	ID             uuid.UUID  `json:"id"`
	Name           string     `json:"name"`
	Key            string     `json:"key"`
	AllowedOrigins []string   `json:"allowedOrigins"`
	CreatedAt      time.Time  `json:"createdAt"`
	LastUsedAt     *time.Time `json:"lastUsedAt,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"` // set by a rotation
	RevokedAt      *time.Time `json:"revokedAt,omitempty"`
}

// KeyInput is the body of creating or changing a key.
type KeyInput struct {
	Name           string   `json:"name"`
	AllowedOrigins []string `json:"allowedOrigins"`
}

// ErrUnknownKey: no such publishable key, or it was revoked or has expired.
var ErrUnknownKey = errors.New("unknown, revoked or expired publishable key")

// ErrOriginNotAllowed: the request's Origin is not on the key's list.
var ErrOriginNotAllowed = errors.New("this origin is not allowed for the publishable key")

const keyColumns = "id, name, key, allowed_origins, created_at, last_used_at, expires_at, revoked_at"

func scanKey(r pgx.Row) (*Key, error) {
	k := &Key{}
	if err := r.Scan(&k.ID, &k.Name, &k.Key, &k.AllowedOrigins, &k.CreatedAt, &k.LastUsedAt, &k.ExpiresAt, &k.RevokedAt); err != nil {
		return nil, err
	}
	return k, nil
}

// NormalizeOrigin turns "https://Shop.Example.com/" into "https://shop.example.com": http(s), a host, an
// optional port, nothing else. ok is false for anything that isn't an origin.
func NormalizeOrigin(s string) (string, bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	if s == "" || len(s) > maxOriginLen {
		return "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host), true
}

func (in *KeyInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) > maxKeyNameLen {
		return fmt.Errorf("%w: name may be at most %d characters", service.ErrValidation, maxKeyNameLen)
	}
	if len(in.AllowedOrigins) == 0 {
		return fmt.Errorf("%w: at least one allowed origin is required (e.g. https://shop.example.com)", service.ErrValidation)
	}
	if len(in.AllowedOrigins) > MaxOrigins {
		return fmt.Errorf("%w: at most %d allowed origins", service.ErrValidation, MaxOrigins)
	}
	out := make([]string, 0, len(in.AllowedOrigins))
	for _, o := range in.AllowedOrigins {
		n, ok := NormalizeOrigin(o)
		if !ok {
			return fmt.Errorf("%w: %q is not an origin (scheme://host[:port], http or https)", service.ErrValidation, o)
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	in.AllowedOrigins = out
	return nil
}

func newPublishableKey() (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	b := make([]byte, keyRandomLen)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b[i] = alphabet[n.Int64()]
	}
	return KeyPrefix + string(b), nil
}

// ListKeys returns an organization's keys, revoked ones included (newest first).
func ListKeys(ctx context.Context, org uuid.UUID) ([]Key, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+keyColumns+" FROM conversion_key WHERE org_id = $1 ORDER BY created_at DESC", org)
	if err != nil {
		return nil, fmt.Errorf("failed to list publishable keys: %w", err)
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *k)
	}
	return out, rows.Err()
}

// CreateKey makes a key for org (at most MaxKeysPerOrg active ones: not revoked, not rotated).
func CreateKey(ctx context.Context, org uuid.UUID, by *uuid.UUID, in KeyInput) (*Key, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return insertKey(ctx, conn, org, by, in)
}

type execQuerier interface {
	querier
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func insertKey(ctx context.Context, q execQuerier, org uuid.UUID, by *uuid.UUID, in KeyInput) (*Key, error) {
	// A rotated key (expires_at set) keeps working through its grace period but doesn't take an active slot,
	// so a key can be rotated when the organization is at the limit.
	var active int
	if err := q.QueryRow(ctx, "SELECT count(*) FROM conversion_key WHERE org_id = $1 AND revoked_at IS NULL AND expires_at IS NULL", org).Scan(&active); err != nil {
		return nil, fmt.Errorf("failed to count publishable keys: %w", err)
	}
	if active >= MaxKeysPerOrg {
		return nil, fmt.Errorf("%w: at most %d publishable keys; revoke one first", service.ErrForbidden, MaxKeysPerOrg)
	}
	id, err := uuid.NewV4()
	if err != nil {
		return nil, err
	}
	key, err := newPublishableKey()
	if err != nil {
		return nil, err
	}
	return scanKey(q.QueryRow(ctx, `INSERT INTO conversion_key (id, org_id, name, key, allowed_origins, created_by)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+keyColumns, id, org, in.Name, key, in.AllowedOrigins, by))
}

// UpdateKey changes a key's name and allowed origins (the key itself stays).
func UpdateKey(ctx context.Context, org, id uuid.UUID, in KeyInput) (*Key, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	k, err := scanKey(conn.QueryRow(ctx, `UPDATE conversion_key SET name = $3, allowed_origins = $4
		WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL RETURNING `+keyColumns, org, id, in.Name, in.AllowedOrigins))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: publishable key %v", service.ErrNotFound, id)
	}
	return k, err
}

// RevokeKey stops a key at once.
func RevokeKey(ctx context.Context, org, id uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE conversion_key SET revoked_at = now() WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL", org, id)
	if err != nil {
		return fmt.Errorf("failed to revoke publishable key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: publishable key %v", service.ErrNotFound, id)
	}
	return nil
}

// RotateKey makes a new key with the same name and origins and lets the old one expire after RotationGrace,
// so pages can be switched to the new key without losing conversions in between. Only an active key can be
// rotated: a key already in its grace period has its replacement.
func RotateKey(ctx context.Context, org, id uuid.UUID, by *uuid.UUID) (*Key, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	var grace int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM conversion_key WHERE org_id = $1 AND revoked_at IS NULL AND expires_at > now()", org).Scan(&grace); err != nil {
		return nil, fmt.Errorf("failed to count rotated keys: %w", err)
	}
	if grace >= maxGraceKeys {
		return nil, fmt.Errorf("%w: at most %d rotated keys in their grace period; revoke one or wait until it expires", service.ErrForbidden, maxGraceKeys)
	}
	var in KeyInput
	err = tx.QueryRow(ctx, `UPDATE conversion_key SET expires_at = now() + $3::interval
		WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL AND expires_at IS NULL
		RETURNING name, allowed_origins`, org, id, fmt.Sprintf("%d seconds", int(RotationGrace.Seconds()))).Scan(&in.Name, &in.AllowedOrigins)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: publishable key %v", service.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to rotate publishable key: %w", err)
	}
	k, err := insertKey(ctx, tx, org, by, in)
	if err != nil {
		return nil, err
	}
	return k, tx.Commit(ctx)
}

// KeyOrg is what the browser endpoint learns from a publishable key.
type KeyOrg struct {
	KeyID uuid.UUID
	OrgID uuid.UUID
}

// Authenticate checks a publishable key and the request's Origin: ErrUnknownKey for a missing, revoked or
// expired key, ErrOriginNotAllowed when origin isn't on its list. The key's last use is updated at most once
// a minute.
func Authenticate(ctx context.Context, key, origin string) (*KeyOrg, error) {
	if !strings.HasPrefix(key, KeyPrefix) || len(key) != len(KeyPrefix)+keyRandomLen {
		return nil, ErrUnknownKey
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var ko KeyOrg
	var origins []string
	var lastUsed *time.Time
	err = conn.QueryRow(ctx, `SELECT id, org_id, allowed_origins, last_used_at FROM conversion_key
		WHERE key = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`, key).Scan(&ko.KeyID, &ko.OrgID, &origins, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnknownKey
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look the publishable key up: %w", err)
	}
	o, ok := NormalizeOrigin(origin)
	if !ok || !slices.Contains(origins, o) {
		return nil, ErrOriginNotAllowed
	}
	if lastUsed == nil || time.Since(*lastUsed) > lastUsedCoarse {
		if _, err := conn.Exec(ctx, "UPDATE conversion_key SET last_used_at = now() WHERE id = $1", ko.KeyID); err != nil {
			return nil, fmt.Errorf("failed to note the key's use: %w", err)
		}
	}
	return &ko, nil
}
