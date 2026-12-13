package shorturl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// GetQR returns the saved QR-code design for a short-URL key, or "{}" if none is stored. The
// caller must have already verified access to the key (e.g. via a scoped RetrieveSQL).
func GetQR(ctx context.Context, key string) (json.RawMessage, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var cfg []byte
	switch err := conn.QueryRow(ctx, "SELECT config FROM shorturl_qr WHERE key = $1", key).Scan(&cfg); {
	case errors.Is(err, pgx.ErrNoRows):
		return json.RawMessage("{}"), nil
	case err != nil:
		return nil, fmt.Errorf("failed to read QR design: %w", err)
	}
	return json.RawMessage(cfg), nil
}

// SetQR upserts the QR-code design (an arbitrary JSON object) for a short-URL key. The caller
// must have already verified owner-or-admin access to the key.
func SetQR(ctx context.Context, key string, config []byte) error {
	if !json.Valid(config) {
		return fmt.Errorf("%w: QR design must be valid JSON", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	_, err = conn.Exec(ctx,
		`INSERT INTO shorturl_qr (key, config, updated_at) VALUES ($1, $2, now())
		 ON CONFLICT (key) DO UPDATE SET config = $2, updated_at = now()`,
		key, config)
	if err != nil {
		return fmt.Errorf("failed to save QR design: %w", err)
	}
	return nil
}
