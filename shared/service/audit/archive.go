package audit

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"sort"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Archive (docs/AUDIT.md, "Retention and archive"). A month older than the retention is written out as gzip
// JSON Lines — one platform file with every entry of the month and a copy per organization — each file read
// back and verified (entry count and SHA-256), recorded in audit_archive, and only then is the month's
// partition dropped. Any failure keeps the partition for the next run. Re-running is safe: files are
// rewritten and their records replaced.

// ArchiveFile is a written, verified archive file.
type ArchiveFile struct {
	ID        uuid.UUID  `json:"id"`
	Month     string     `json:"month"` // YYYY-MM
	OrgID     *uuid.UUID `json:"orgId,omitempty"`
	OrgName   string     `json:"orgName,omitempty"`
	Location  string     `json:"location"`
	Entries   int64      `json:"entries"`
	SHA256    string     `json:"sha256"`
	Bytes     int64      `json:"bytes"`
	CreatedAt time.Time  `json:"createdAt"`
}

// Key is the file's key inside the store.
func (f ArchiveFile) Key() string {
	m, _ := time.Parse("2006-01", f.Month)
	return archiveKey(m, f.OrgID)
}

func archiveKey(month time.Time, org *uuid.UUID) string {
	name := "platform"
	if org != nil {
		name = "org-" + org.String()
	}
	return fmt.Sprintf("%04d/%02d/%s.jsonl.gz", month.Year(), int(month.Month()), name)
}

var partitionName = regexp.MustCompile(`^audit_log_y(\d{4})m(\d{2})$`)

// Partition is one month of the live table.
type Partition struct {
	Name  string
	Month time.Time
}

// Partitions lists the audit_log partitions, oldest first.
func Partitions(ctx context.Context) ([]Partition, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'audit_log'::regclass`)
	if err != nil {
		return nil, fmt.Errorf("failed to list audit partitions: %w", err)
	}
	defer rows.Close()
	var out []Partition
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		m := partitionName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		t, err := time.Parse("2006-01", m[1]+"-"+m[2])
		if err != nil {
			continue
		}
		out = append(out, Partition{Name: name, Month: t})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Month.Before(out[j].Month) })
	return out, rows.Err()
}

// ArchiveReport says what one archive run did.
type ArchiveReport struct {
	Archived []string // months archived and dropped (YYYY-MM)
	Failed   []string // months kept because something failed
	Files    int
}

// ArchiveExpired archives and drops every month older than retentionMonths (counting back from the current
// month). With a nil store nothing is dropped: archiving is off, and data is never discarded silently.
func ArchiveExpired(ctx context.Context, store Store, retentionMonths int, at time.Time) (ArchiveReport, error) {
	var rep ArchiveReport
	if retentionMonths < 1 {
		retentionMonths = 1
	}
	cutoff := monthOf(at).AddDate(0, -retentionMonths, 0)
	parts, err := Partitions(ctx)
	if err != nil {
		return rep, err
	}
	var expired []Partition
	for _, p := range parts {
		if p.Month.Before(cutoff) {
			expired = append(expired, p)
		}
	}
	if len(expired) == 0 {
		return rep, nil
	}
	if store == nil {
		slog.Warn("audit: months are past the retention but AUDIT_ARCHIVE is not set; keeping them (set AUDIT_ARCHIVE to archive and drop them)",
			"months", len(expired), "oldest", expired[0].Month.Format("2006-01"))
		return rep, nil
	}
	for _, p := range expired {
		n, err := ArchiveMonth(ctx, store, p)
		if err != nil {
			slog.Error("audit: archiving a month failed; its partition is kept for the next run", "month", p.Month.Format("2006-01"), "error", err)
			rep.Failed = append(rep.Failed, p.Month.Format("2006-01"))
			continue
		}
		rep.Archived = append(rep.Archived, p.Month.Format("2006-01"))
		rep.Files += n
	}
	if len(rep.Failed) > 0 {
		return rep, fmt.Errorf("audit: %d month(s) could not be archived", len(rep.Failed))
	}
	return rep, nil
}

// ArchiveMonth writes, verifies and records the files of one partition, then drops it. Returns the number
// of files.
func ArchiveMonth(ctx context.Context, store Store, p Partition) (int, error) {
	if !partitionName.MatchString(p.Name) {
		return 0, fmt.Errorf("not an audit partition: %q", p.Name)
	}
	ident := pgx.Identifier{p.Name}.Sanitize()
	files := []ArchiveFile{}

	// 1. the platform file: every entry of the month, in time order
	pf, err := writeAndVerify(ctx, store, p.Month, nil, "",
		"SELECT "+selectCols+" FROM "+ident+" ORDER BY occurred_at, id", nil)
	if err != nil {
		return 0, err
	}
	files = append(files, pf)

	// 2. a copy per organization
	orgs, err := monthOrgs(ctx, ident)
	if err != nil {
		return 0, err
	}
	var orgTotal int64
	for _, o := range orgs {
		f, err := writeAndVerify(ctx, store, p.Month, &o.id, o.name,
			"SELECT "+selectCols+" FROM "+ident+" WHERE org_id = $1 ORDER BY occurred_at, id", []any{o.id})
		if err != nil {
			return 0, err
		}
		orgTotal += f.Entries
		files = append(files, f)
	}

	// 3. record the files, re-check the counts under a lock, drop the partition — one transaction
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit
	if _, err := tx.Exec(ctx, "LOCK TABLE "+ident+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return 0, err
	}
	var total, withOrg int64
	if err := tx.QueryRow(ctx, "SELECT count(*), count(org_id) FROM "+ident).Scan(&total, &withOrg); err != nil {
		return 0, err
	}
	if total != pf.Entries || withOrg != orgTotal {
		return 0, fmt.Errorf("the month changed while it was archived (%d/%d rows, %d/%d written); retrying next run",
			total, withOrg, pf.Entries, orgTotal)
	}
	month := p.Month.Format("2006-01-02")
	for _, f := range files {
		if _, err := tx.Exec(ctx, `INSERT INTO audit_archive (id, month, org_id, org_name, location, entries, sha256, bytes)
			VALUES ($1, $2::date, $3, NULLIF($4, ''), $5, $6, $7, $8)
			ON CONFLICT (month, COALESCE(org_id, '00000000-0000-0000-0000-000000000000'::UUID)) DO UPDATE SET
				org_name = EXCLUDED.org_name, location = EXCLUDED.location, entries = EXCLUDED.entries,
				sha256 = EXCLUDED.sha256, bytes = EXCLUDED.bytes, created_at = now()`,
			f.ID, month, f.OrgID, f.OrgName, f.Location, f.Entries, f.SHA256, f.Bytes); err != nil {
			return 0, fmt.Errorf("failed to record archive file: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, "DROP TABLE "+ident); err != nil {
		return 0, fmt.Errorf("failed to drop partition %s: %w", p.Name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	forgetPartition(p.Month)
	slog.Info("audit: month archived and dropped", "month", p.Month.Format("2006-01"), "entries", pf.Entries, "files", len(files))
	return len(files), nil
}

type monthOrg struct {
	id   uuid.UUID
	name string
}

func monthOrgs(ctx context.Context, ident string) ([]monthOrg, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT org_id, COALESCE((array_agg(org_name ORDER BY occurred_at DESC) FILTER (WHERE org_name IS NOT NULL))[1], '')
		FROM `+ident+` WHERE org_id IS NOT NULL GROUP BY org_id ORDER BY org_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []monthOrg
	for rows.Next() {
		var o monthOrg
		if err := rows.Scan(&o.id, &o.name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// hashWriter counts and hashes what passes through it.
type hashWriter struct {
	w io.Writer
	h hashState
	n int64
}

type hashState interface {
	io.Writer
	Sum([]byte) []byte
}

func (h *hashWriter) Write(p []byte) (int, error) {
	n, err := h.w.Write(p)
	h.n += int64(n)
	_, _ = h.h.Write(p[:n])
	return n, err
}

// writeAndVerify streams the query's entries into a gzip JSON Lines temp file, uploads it, reads it back and
// checks the bytes' SHA-256 and the number of entries.
func writeAndVerify(ctx context.Context, store Store, month time.Time, org *uuid.UUID, orgName, sql string, args []any) (ArchiveFile, error) {
	key := archiveKey(month, org)
	f := ArchiveFile{Month: month.Format("2006-01"), OrgID: org, OrgName: orgName, Location: store.Location(key)}
	id, err := uuid.NewV7()
	if err != nil {
		return f, err
	}
	f.ID = id

	tmp, err := os.CreateTemp("", "audit-archive-*.jsonl.gz")
	if err != nil {
		return f, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()

	hw := &hashWriter{w: tmp, h: sha256.New()}
	gz := gzip.NewWriter(hw)
	enc := json.NewEncoder(gz)
	enc.SetEscapeHTML(false)
	conn, err := db.Get(ctx)
	if err != nil {
		return f, err
	}
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		conn.Release()
		return f, fmt.Errorf("failed to read %s: %w", key, err)
	}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			rows.Close()
			conn.Release()
			return f, err
		}
		if err := enc.Encode(e); err != nil {
			rows.Close()
			conn.Release()
			return f, err
		}
		f.Entries++
	}
	rows.Close()
	conn.Release()
	if err := rows.Err(); err != nil {
		return f, err
	}
	if err := gz.Close(); err != nil {
		return f, err
	}
	f.Bytes = hw.n
	f.SHA256 = hex.EncodeToString(hw.h.Sum(nil))

	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return f, err
	}
	if err := store.Put(ctx, key, tmp, f.Bytes); err != nil {
		return f, fmt.Errorf("failed to store %s: %w", key, err)
	}
	if err := Verify(ctx, store, key, f.Entries, f.SHA256); err != nil {
		return f, err
	}
	f.CreatedAt = time.Now().UTC()
	return f, nil
}

// ErrVerify is returned when a stored archive file doesn't match what was written.
var ErrVerify = errors.New("archive verification failed")

// Verify reads a stored file back and checks its SHA-256 and that it holds `entries` well-formed entries.
func Verify(ctx context.Context, store Store, key string, entries int64, sum string) error {
	r, err := store.Open(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: can't read %s back: %w", ErrVerify, key, err)
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	gz, err := gzip.NewReader(io.TeeReader(r, h))
	if err != nil {
		return fmt.Errorf("%w: %s is not gzip: %w", ErrVerify, key, err)
	}
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var n int64
	for sc.Scan() {
		var probe struct {
			ID     uuid.UUID `json:"id"`
			Action string    `json:"action"`
		}
		if err := json.Unmarshal(sc.Bytes(), &probe); err != nil || probe.ID == uuid.Nil || probe.Action == "" {
			return fmt.Errorf("%w: %s line %d is not an audit entry", ErrVerify, key, n+1)
		}
		n++
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrVerify, key, err)
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrVerify, key, err)
	}
	_, _ = io.Copy(h, r) // anything after the gzip stream
	if n != entries {
		return fmt.Errorf("%w: %s holds %d entries, %d were written", ErrVerify, key, n, entries)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%w: %s SHA-256 %s, expected %s", ErrVerify, key, got, sum)
	}
	return nil
}

// ListArchives lists the recorded archive files, newest month first (optionally one organization's).
func ListArchives(ctx context.Context, org *uuid.UUID) ([]ArchiveFile, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT id, to_char(month, 'YYYY-MM'), org_id, COALESCE(org_name, ''), location, entries, sha256, bytes, created_at
		FROM audit_archive WHERE ($1::uuid IS NULL OR org_id = $1) ORDER BY month DESC, org_id NULLS FIRST, org_name`, org)
	if err != nil {
		return nil, fmt.Errorf("failed to list audit archives: %w", err)
	}
	defer rows.Close()
	out := []ArchiveFile{}
	for rows.Next() {
		var f ArchiveFile
		if err := rows.Scan(&f.ID, &f.Month, &f.OrgID, &f.OrgName, &f.Location, &f.Entries, &f.SHA256, &f.Bytes, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetArchive loads one archive file's record.
func GetArchive(ctx context.Context, id uuid.UUID) (ArchiveFile, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return ArchiveFile{}, err
	}
	defer conn.Release()
	var f ArchiveFile
	err = conn.QueryRow(ctx, `SELECT id, to_char(month, 'YYYY-MM'), org_id, COALESCE(org_name, ''), location, entries, sha256, bytes, created_at
		FROM audit_archive WHERE id = $1`, id).Scan(&f.ID, &f.Month, &f.OrgID, &f.OrgName, &f.Location, &f.Entries, &f.SHA256, &f.Bytes, &f.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, fmt.Errorf("%w: archive file %s", service.ErrNotFound, id)
	}
	return f, err
}
