// Package logincode implements passwordless one-time sign-in codes. The CODE is the auth tool and is
// channel-agnostic: Request generates and stores a code, then hands it to a Channel to deliver (email
// today; SMS/WhatsApp are just future Channel implementations). Verify checks a submitted code with a
// short expiry, single-use, and an attempt cap. See docs/AUTH.md.
package logincode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
)

const (
	codeTTL     = 10 * time.Minute
	maxAttempts = 5 // wrong tries before the code is burned (6 digits → lockout matters)
)

// Known channel names. The "enum" lives here in code (where the Channel implementations are), not as a
// DB CHECK — so adding a channel is a code change, not a migration. The column is a plain VARCHAR; the
// value is always set from a Channel's Name(), never from user input.
const (
	ChannelEmail    = "email"
	ChannelSMS      = "sms"      // reserved for a future Channel
	ChannelWhatsApp = "whatsapp" // reserved for a future Channel
)

// Channel delivers a login code to a destination over some medium. Email is the first implementation;
// SMS/WhatsApp slot in later with no change to the code mechanics.
type Channel interface {
	Name() string // 'email', 'sms', …
	Send(ctx context.Context, destination, code string) error
}

// normalize canonicalizes a destination so request and verify agree (lowercasing is a no-op for phone
// numbers and the right thing for email).
func normalize(destination string) string {
	return strings.ToLower(strings.TrimSpace(destination))
}

// genCode returns a cryptographically-random zero-padded 6-digit code.
func genCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		n = big.NewInt(0)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// Request generates a one-time code for destination, stores it (replacing any prior code), and sends
// it via ch. Returns an error only on storage/delivery failure — callers stay enumeration-safe.
func Request(ctx context.Context, ch Channel, destination string) error {
	dest := normalize(destination)
	code := genCode()
	hash, err := auth.HashPassword(code)
	if err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx,
		`INSERT INTO login_code (channel, destination, code_hash, expires_at, attempts)
		 VALUES ($1, $2, $3, now() + $4::interval, 0)
		 ON CONFLICT (channel, destination)
		 DO UPDATE SET code_hash = $3, expires_at = now() + $4::interval, attempts = 0, created_at = now()`,
		ch.Name(), dest, hash, fmt.Sprintf("%d seconds", int(codeTTL.Seconds())))
	if err != nil {
		return fmt.Errorf("failed to store login code: %w", err)
	}
	return ch.Send(ctx, dest, code)
}

// Verify checks a submitted code for (channel, destination). On success it burns the code (single-use)
// and returns true. Expired, over-attempted, or wrong codes return false; a wrong code increments the
// attempt counter and burns it at the cap.
func Verify(ctx context.Context, channel, destination, code string) (bool, error) {
	dest := normalize(destination)
	conn, err := db.Get(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()

	var hash string
	var expiresAt time.Time
	var attempts int
	err = conn.QueryRow(ctx, "SELECT code_hash, expires_at, attempts FROM login_code WHERE channel = $1 AND destination = $2", channel, dest).
		Scan(&hash, &expiresAt, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	const burn = "DELETE FROM login_code WHERE channel = $1 AND destination = $2"
	if time.Now().After(expiresAt) || attempts >= maxAttempts {
		_, _ = conn.Exec(ctx, burn, channel, dest)
		return false, nil
	}
	if auth.CheckPassword(hash, code) {
		_, _ = conn.Exec(ctx, burn, channel, dest)
		return true, nil
	}
	_, _ = conn.Exec(ctx, "UPDATE login_code SET attempts = attempts + 1 WHERE channel = $1 AND destination = $2", channel, dest)
	return false, nil
}
