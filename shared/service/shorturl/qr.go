package shorturl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// A short link can have several QR codes. Each encodes <short url>?qr=<ref>, so a scan is counted as a
// QR scan of that particular code (e.g. "flyer" vs "poster"). The caller must have already verified
// access to the link (e.g. via a scoped RetrieveSQL) and, for changes, owner-or-admin rights.

// QRCode is one QR code of a short link: a ref (in the encoded URL), a display name and its design.
type QRCode struct {
	ID        uuid.UUID       `json:"id"`
	Ref       string          `json:"ref"`
	Name      string          `json:"name"`
	Config    json.RawMessage `json:"config"`
	CreatedAt time.Time       `json:"createdAt"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// DefaultQRRef is the ref of a link's first QR code (also what the old single-design QR became).
const DefaultQRRef = "qr"

var qrRefRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidQRRef reports whether ref is a usable ref: 1-32 chars of [a-z0-9-], not starting with "-".
func ValidQRRef(ref string) bool { return qrRefRE.MatchString(ref) }

// slugRef derives a ref from a name ("Spring flyer #2" -> "spring-flyer-2"); "" when nothing usable is left.
func slugRef(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 28 { // room for a "-NN" suffix
			break
		}
	}
	return strings.TrimRight(b.String(), "-")
}

const qrColumns = "id, ref, name, config, created_at, updated_at"

func scanQR(row pgx.Row) (*QRCode, error) {
	q := &QRCode{}
	var cfg []byte
	if err := row.Scan(&q.ID, &q.Ref, &q.Name, &cfg, &q.CreatedAt, &q.UpdatedAt); err != nil {
		return nil, err
	}
	q.Config = cfg
	return q, nil
}

// ListQRCodes returns a link's QR codes, oldest first.
func ListQRCodes(ctx context.Context, key string) ([]QRCode, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+qrColumns+" FROM qr_code WHERE key = $1 ORDER BY created_at, ref", key)
	if err != nil {
		return nil, fmt.Errorf("failed to list QR codes: %w", err)
	}
	defer rows.Close()
	out := []QRCode{}
	for rows.Next() {
		q, err := scanQR(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read QR code: %w", err)
		}
		out = append(out, *q)
	}
	return out, rows.Err()
}

// CountQRCodes returns how many QR codes a link has.
func CountQRCodes(ctx context.Context, key string) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM qr_code WHERE key = $1", key).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count QR codes: %w", err)
	}
	return n, nil
}

// CreateQRCode adds a QR code to a link. With customRefs (a plan feature), an explicit ref must be valid
// and unused (ErrConflict), and an empty one is derived from the name. Without it, an explicit ref is refused
// (ErrForbidden) and refs are assigned in order: qr, qr-2, qr-3, … Either way a derived ref is made unique
// with a numeric suffix.
func CreateQRCode(ctx context.Context, key, ref, name string, config []byte, customRefs bool) (*QRCode, error) {
	if len(config) == 0 {
		config = []byte("{}")
	}
	if !json.Valid(config) {
		return nil, fmt.Errorf("%w: QR design must be valid JSON", service.ErrValidation)
	}
	name = strings.TrimSpace(name)
	if len(name) > 128 {
		return nil, fmt.Errorf("%w: QR code name is longer than 128 characters", service.ErrValidation)
	}
	explicit := ref != ""
	if explicit && !customRefs {
		return nil, fmt.Errorf("%w: choosing a QR code's ref is not included in your plan", service.ErrForbidden)
	}
	if explicit && !ValidQRRef(ref) {
		return nil, fmt.Errorf("%w: ref must be 1-32 characters of a-z, 0-9 and '-'", service.ErrValidation)
	}
	base := ref
	if !explicit {
		if base = slugRef(name); base == "" || !customRefs {
			base = DefaultQRRef
		}
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	for i := 1; i <= 100; i++ {
		try := base
		if i > 1 {
			try = base + "-" + strconv.Itoa(i)
		}
		q, err := scanQR(conn.QueryRow(ctx,
			"INSERT INTO qr_code (id, key, ref, name, config) VALUES ($1, $2, $3, $4, $5) RETURNING "+qrColumns,
			uuid.Must(uuid.NewV4()), key, try, name, config))
		var pgErr *pgconn.PgError
		switch {
		case err == nil:
			return q, nil
		case errors.As(err, &pgErr) && pgErr.Code == "23505": // ref taken
			if explicit {
				return nil, fmt.Errorf("%w: this link already has a QR code with ref %q", service.ErrConflict, ref)
			}
		case errors.As(err, &pgErr) && pgErr.Code == "23503": // no such link
			return nil, fmt.Errorf("%w: short URL %q", service.ErrNotFound, key)
		default:
			return nil, fmt.Errorf("failed to create QR code: %w", err)
		}
	}
	return nil, fmt.Errorf("%w: no free ref for %q", service.ErrConflict, base)
}

// UpdateQRCode renames a QR code and/or replaces its design (nil leaves it as is). The ref never changes:
// it is printed in the code.
func UpdateQRCode(ctx context.Context, key, ref string, name *string, config []byte) (*QRCode, error) {
	if config != nil && !json.Valid(config) {
		return nil, fmt.Errorf("%w: QR design must be valid JSON", service.ErrValidation)
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		if len(n) > 128 {
			return nil, fmt.Errorf("%w: QR code name is longer than 128 characters", service.ErrValidation)
		}
		name = &n
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	q, err := scanQR(conn.QueryRow(ctx, `UPDATE qr_code SET name = COALESCE($3, name), config = COALESCE($4, config), updated_at = now()
		WHERE key = $1 AND ref = $2 RETURNING `+qrColumns, key, ref, name, config))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: QR code %q", service.ErrNotFound, ref)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to update QR code: %w", err)
	}
	return q, nil
}

// DeleteQRCode removes a QR code. Scans already counted stay in the stats under its ref.
func DeleteQRCode(ctx context.Context, key, ref string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "DELETE FROM qr_code WHERE key = $1 AND ref = $2", key, ref)
	if err != nil {
		return fmt.Errorf("failed to delete QR code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: QR code %q", service.ErrNotFound, ref)
	}
	return nil
}

// GetQR returns the design of the link's first QR code, or "{}" if it has none (the single-QR API).
func GetQR(ctx context.Context, key string) (json.RawMessage, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var cfg []byte
	switch err := conn.QueryRow(ctx, "SELECT config FROM qr_code WHERE key = $1 ORDER BY created_at, ref LIMIT 1", key).Scan(&cfg); {
	case errors.Is(err, pgx.ErrNoRows):
		return json.RawMessage("{}"), nil
	case err != nil:
		return nil, fmt.Errorf("failed to read QR design: %w", err)
	}
	return json.RawMessage(cfg), nil
}

// SetQR saves the design of the link's first QR code, creating it (ref "qr") if the link has none
// (the single-QR API).
func SetQR(ctx context.Context, key string, config []byte) error {
	if !json.Valid(config) {
		return fmt.Errorf("%w: QR design must be valid JSON", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, `UPDATE qr_code SET config = $2, updated_at = now()
		WHERE id = (SELECT id FROM qr_code WHERE key = $1 ORDER BY created_at, ref LIMIT 1)`, key, config)
	if err != nil {
		return fmt.Errorf("failed to save QR design: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	_, err = conn.Exec(ctx, `INSERT INTO qr_code (id, key, ref, name, config) VALUES ($1, $2, $3, 'QR code', $4)
		ON CONFLICT (key, ref) DO UPDATE SET config = EXCLUDED.config, updated_at = now()`,
		uuid.Must(uuid.NewV4()), key, DefaultQRRef, config)
	if err != nil {
		return fmt.Errorf("failed to save QR design: %w", err)
	}
	return nil
}
