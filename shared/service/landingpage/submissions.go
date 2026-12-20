package landingpage

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Form submissions of form pages, stored for the page's organization (docs/NOTIFICATIONS.md, "Form
// submissions"). Only the posted fields are kept: no IP address, no user agent.

// Limits on what one submission stores.
const (
	MaxSubmissionFields     = 100
	MaxSubmissionKeyLength  = 128
	MaxSubmissionValueChars = 10_000
)

// Submission is one stored form submission.
type Submission struct {
	ID        uuid.UUID      `json:"id"`
	PageID    uuid.UUID      `json:"pageId"`
	Fields    map[string]any `json:"fields"` // string, or a list of strings for a repeated field
	EventID   *uuid.UUID     `json:"eventId,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
}

// CleanFields bounds posted values for storage: at most MaxSubmissionFields fields (the first by name),
// keys cut to MaxSubmissionKeyLength, values to MaxSubmissionValueChars; one value → string,
// several → list.
func CleanFields(values map[string][]string) map[string]any {
	out := make(map[string]any, len(values))
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		vs := values[k]
		if len(out) >= MaxSubmissionFields {
			break
		}
		if k = cut(k, MaxSubmissionKeyLength); k == "" {
			continue
		}
		if len(vs) == 1 {
			out[k] = cut(vs[0], MaxSubmissionValueChars)
			continue
		}
		list := make([]string, 0, len(vs))
		for _, v := range vs {
			list = append(list, cut(v, MaxSubmissionValueChars))
		}
		out[k] = list
	}
	return out
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Execer is a transaction or a connection.
type Execer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// StoreSubmission saves a submission (ID and CreatedAt set here) with q, typically a transaction that
// also publishes its form.submitted event.
func StoreSubmission(ctx context.Context, q Execer, s *Submission, orgID *uuid.UUID) error {
	fields, err := json.Marshal(s.Fields)
	if err != nil {
		return err
	}
	s.ID = uuid.Must(uuid.NewV4())
	if err := q.QueryRow(ctx, `INSERT INTO form_submission (id, landing_page_id, organization_id, fields, event_id) VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
		s.ID, s.PageID, orgID, fields, s.EventID).Scan(&s.CreatedAt); err != nil {
		return fmt.Errorf("failed to store the form submission: %w", err)
	}
	return nil
}

// ListSubmissions returns a page's submissions, newest first (before pages; limit ≤ 1000), and how
// many the page has. orgScope nil = any page (superadmin).
func ListSubmissions(ctx context.Context, pageID uuid.UUID, orgScope *uuid.UUID, before *time.Time, limit int) ([]Submission, int, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Release()
	var total int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM form_submission s JOIN landingpage p ON p.id = s.landing_page_id
		WHERE s.landing_page_id = $1 AND ($2::uuid IS NULL OR p.organization_id = $2)`, pageID, orgScope).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := conn.Query(ctx, `SELECT s.id, s.landing_page_id, s.fields, s.event_id, s.created_at
		FROM form_submission s JOIN landingpage p ON p.id = s.landing_page_id
		WHERE s.landing_page_id = $1 AND ($2::uuid IS NULL OR p.organization_id = $2) AND ($3::timestamptz IS NULL OR s.created_at < $3)
		ORDER BY s.created_at DESC LIMIT $4`, pageID, orgScope, before, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list submissions: %w", err)
	}
	defer rows.Close()
	out := []Submission{}
	for rows.Next() {
		var s Submission
		var fields []byte
		if err := rows.Scan(&s.ID, &s.PageID, &fields, &s.EventID, &s.CreatedAt); err != nil {
			return nil, 0, err
		}
		if err := json.Unmarshal(fields, &s.Fields); err != nil {
			return nil, 0, err
		}
		out = append(out, s)
	}
	return out, total, rows.Err()
}

// DeleteSubmissions deletes submissions of a page (ids empty = all of them); returns how many.
func DeleteSubmissions(ctx context.Context, pageID uuid.UUID, orgScope *uuid.UUID, ids []uuid.UUID) (int, error) {
	if ids == nil {
		ids = []uuid.UUID{}
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, `DELETE FROM form_submission s USING landingpage p
		WHERE p.id = s.landing_page_id AND s.landing_page_id = $1 AND ($2::uuid IS NULL OR p.organization_id = $2)
		AND (cardinality($3::uuid[]) = 0 OR s.id = ANY($3))`, pageID, orgScope, ids)
	if err != nil {
		return 0, fmt.Errorf("failed to delete submissions: %w", err)
	}
	if len(ids) == 1 && tag.RowsAffected() == 0 {
		return 0, fmt.Errorf("%w: no such submission", service.ErrNotFound)
	}
	return int(tag.RowsAffected()), nil
}
