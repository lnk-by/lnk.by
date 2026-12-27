// Package apitoken stores API tokens: a member's key for calling the API in one organization. Only a
// SHA-256 hash of a token is stored; the token itself is shown once, when it is created.
package apitoken

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Prefix starts every token, so it is recognisable (and findable by secret scanners) and the server can tell
// it from a session JWT.
const Prefix = "lnk_"

const (
	secretLen = 40 // base-62 characters after the prefix: ~238 bits
	shownLen  = len(Prefix) + 6
	maxName   = 128
)

const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// Token is a stored token, without its secret.
type Token struct {
	ID             uuid.UUID  `json:"id"`
	OrganizationID uuid.UUID  `json:"organizationId"`
	CustomerID     uuid.UUID  `json:"customerId"`
	Email          string     `json:"email,omitempty"` // of the member it belongs to (lists only)
	Name           string     `json:"name"`
	Prefix         string     `json:"prefix"` // the token's first characters, e.g. lnk_a1B2c3
	CreatedAt      time.Time  `json:"createdAt"`
	LastUsedAt     *time.Time `json:"lastUsedAt,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
}

// Owner is what a valid token authenticates as.
type Owner struct {
	TokenID        uuid.UUID
	OrganizationID uuid.UUID
	CustomerID     uuid.UUID
	Email          string
	Name           string // the token's name (for the audit log)
}

// Looks reports whether raw has the shape of an API token (it may still be unknown or expired).
func Looks(raw string) bool { return strings.HasPrefix(raw, Prefix) }

func hash(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}

func generate() (string, error) {
	var b strings.Builder
	b.WriteString(Prefix)
	n := big.NewInt(int64(len(alphabet)))
	for range secretLen {
		i, err := rand.Int(rand.Reader, n)
		if err != nil {
			return "", fmt.Errorf("failed to generate token: %w", err)
		}
		b.WriteByte(alphabet[i.Int64()])
	}
	return b.String(), nil
}

const columns = "t.id, t.organization_id, t.customer_id, c.email, t.name, t.prefix, t.created_at, t.last_used_at, t.expires_at"

func scan(row pgx.Row) (*Token, error) {
	t := &Token{}
	if err := row.Scan(&t.ID, &t.OrganizationID, &t.CustomerID, &t.Email, &t.Name, &t.Prefix, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt); err != nil {
		return nil, err
	}
	return t, nil
}

// Create stores a new token for a member of an organization and returns it with its secret, which is never
// available again. ttl 0 = never expires. The caller checks the plan's limit (Count) and the membership.
func Create(ctx context.Context, orgID, customerID uuid.UUID, name string, ttl time.Duration) (*Token, string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return nil, "", fmt.Errorf("%w: a token needs a name", service.ErrValidation)
	case len(name) > maxName:
		return nil, "", fmt.Errorf("%w: token name is longer than %d characters", service.ErrValidation, maxName)
	case ttl < 0:
		return nil, "", fmt.Errorf("%w: expiry must be in the future", service.ErrValidation)
	}
	raw, err := generate()
	if err != nil {
		return nil, "", err
	}
	var expires *time.Time
	if ttl > 0 {
		e := time.Now().Add(ttl)
		expires = &e
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	id := uuid.Must(uuid.NewV4())
	_, err = conn.Exec(ctx, `INSERT INTO api_token (id, organization_id, customer_id, name, prefix, token_hash, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, orgID, customerID, name, raw[:shownLen], hash(raw), expires)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return nil, "", fmt.Errorf("%w: not a member of this organization", service.ErrForbidden)
	}
	if err != nil {
		return nil, "", fmt.Errorf("failed to create API token: %w", err)
	}
	t, err := scan(conn.QueryRow(ctx, "SELECT "+columns+" FROM api_token t JOIN customer c ON c.id = t.customer_id WHERE t.id = $1", id))
	if err != nil {
		return nil, "", fmt.Errorf("failed to read API token: %w", err)
	}
	return t, raw, nil
}

// List returns an organization's tokens, newest first: every member's when customerID is nil, else one member's.
func List(ctx context.Context, orgID uuid.UUID, customerID *uuid.UUID) ([]Token, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+columns+` FROM api_token t JOIN customer c ON c.id = t.customer_id
		WHERE t.organization_id = $1 AND ($2::uuid IS NULL OR t.customer_id = $2) ORDER BY t.created_at DESC`, orgID, customerID)
	if err != nil {
		return nil, fmt.Errorf("failed to list API tokens: %w", err)
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read API token: %w", err)
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// Count returns how many tokens an organization has. Expired ones count until they are deleted, so the list
// and the limit always agree.
func Count(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM api_token WHERE organization_id = $1", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count API tokens: %w", err)
	}
	return n, nil
}

// Delete revokes a token of an organization; with customerID set, only if it is that member's.
func Delete(ctx context.Context, orgID, id uuid.UUID, customerID *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, `DELETE FROM api_token WHERE id = $1 AND organization_id = $2 AND ($3::uuid IS NULL OR customer_id = $3)`,
		id, orgID, customerID)
	if err != nil {
		return fmt.Errorf("failed to delete API token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: API token %v", service.ErrNotFound, id)
	}
	return nil
}

// ErrUnknown means the token doesn't exist (any more) or has expired.
var ErrUnknown = errors.New("unknown or expired API token")

// Authenticate finds the owner of a token and notes its use (at most once a minute, to spare the database).
func Authenticate(ctx context.Context, raw string) (*Owner, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	o := &Owner{}
	var lastUsed *time.Time
	err = conn.QueryRow(ctx, `SELECT t.id, t.organization_id, t.customer_id, c.email, t.name, t.last_used_at
		FROM api_token t JOIN customer c ON c.id = t.customer_id
		WHERE t.token_hash = $1 AND (t.expires_at IS NULL OR t.expires_at > now())`, hash(raw)).
		Scan(&o.TokenID, &o.OrganizationID, &o.CustomerID, &o.Email, &o.Name, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up API token: %w", err)
	}
	if lastUsed == nil || time.Since(*lastUsed) > time.Minute {
		if _, err := conn.Exec(ctx, "UPDATE api_token SET last_used_at = now() WHERE id = $1", o.TokenID); err != nil {
			return nil, fmt.Errorf("failed to note API token use: %w", err)
		}
	}
	return o, nil
}
