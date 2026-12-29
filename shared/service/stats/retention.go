package stats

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
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/entitlement"
)

// Retention of click_event (docs/CLICK_EVENTS.md). Clicks are kept in monthly partitions for as long as the
// longest finite plan history needs (statsHistoryDays + PurgeGraceDays); a shorter plan is enforced when
// stats are read (ClampHistory, Retrieve's since). A month past that is dropped whole, after:
//   - its clicks are added to each link's archived_clicks (its bot clicks to archived_bot_clicks too), so
//     lifetime totals and total limits keep counting (humans only);
//   - the clicks of organizations whose plan keeps stats without limit are written to CLICK_ARCHIVE (gzip
//     JSON Lines, one file per organization), read back and verified, and recorded in click_archive.
//
// Without CLICK_ARCHIVE a month that holds such clicks is kept: data is never discarded silently.
//
// Each month of click_event has a sibling partition of exit_event (docs/FLOWS.md), created by the same
// function. It goes with its month: its rows are archived in the same file and it is dropped in the same
// transaction.

// PurgeGraceDays is kept beyond a plan's history limit, so an org that upgrades soon after hitting the
// limit still gets its recent history back.
const PurgeGraceDays = 30

// defaultHistoryDays is the history kept when no organization has a finite plan.
const defaultHistoryDays = 30

// RetentionConfig configures the click job.
type RetentionConfig struct {
	Store       audit.Store // CLICK_ARCHIVE (s3://bucket/prefix/ or file:///dir/); nil = no archive
	AheadMonths int         // partitions created ahead, default 2
}

// RetentionConfigFromEnv reads CLICK_ARCHIVE.
func RetentionConfigFromEnv(ctx context.Context) (RetentionConfig, error) {
	c := RetentionConfig{AheadMonths: 2}
	raw := strings.TrimSpace(os.Getenv("CLICK_ARCHIVE"))
	if raw == "" {
		return c, nil
	}
	store, err := audit.ParseStore(ctx, raw)
	if err != nil {
		return c, fmt.Errorf("CLICK_ARCHIVE: %w", err)
	}
	c.Store = store
	return c, nil
}

// RetentionReport says what one run did.
type RetentionReport struct {
	Dropped []string // months folded, archived where needed, and dropped (YYYY-MM)
	Kept    []string // expired months kept (no archive configured, or a step failed)
	Files   int
}

// EnsurePartitions makes sure the current month and the next `ahead` months have partitions.
func EnsurePartitions(ctx context.Context, ahead int) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT click_ensure_partitions($1)", ahead); err != nil {
		return fmt.Errorf("failed to create click partitions: %w", err)
	}
	return nil
}

// RunRetention runs the click job once: partitions ahead, then expired months dropped.
func RunRetention(ctx context.Context, cfg RetentionConfig, now time.Time) (RetentionReport, error) {
	var rep RetentionReport
	if err := EnsurePartitions(ctx, cfg.AheadMonths); err != nil {
		return rep, err
	}
	if err := WipeExpiredSecrets(ctx, now); err != nil {
		return rep, err
	}
	// housekeeping of a small neighbour: the flagged-attempt events past their window (docs/FRAUD_EVENTS.md)
	if _, err := blocked.PurgeEvents(ctx, now); err != nil {
		return rep, err
	}
	keepDays, unlimited, err := historyNeeds(ctx)
	if err != nil {
		return rep, err
	}
	cutoff := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -(keepDays + PurgeGraceDays))
	parts, err := Partitions(ctx)
	if err != nil {
		return rep, err
	}
	var errs []string
	for _, p := range parts {
		if p.Month.AddDate(0, 1, 0).After(cutoff) {
			break // oldest first: the rest are newer
		}
		n, err := dropMonth(ctx, cfg.Store, p, unlimited)
		if err != nil {
			slog.Warn("clicks: an expired month is kept", "month", p.Month.Format("2006-01"), "reason", err)
			rep.Kept = append(rep.Kept, p.Month.Format("2006-01"))
			if !errors.Is(err, errNoArchive) {
				errs = append(errs, err.Error())
			}
			continue
		}
		rep.Dropped = append(rep.Dropped, p.Month.Format("2006-01"))
		rep.Files += n
	}
	if len(errs) > 0 {
		return rep, fmt.Errorf("click retention: %s", strings.Join(errs, "; "))
	}
	return rep, nil
}

// historyNeeds returns the longest finite statsHistoryDays among the organizations (at least
// defaultHistoryDays) and the organizations whose plan keeps stats without limit.
func historyNeeds(ctx context.Context) (int, map[uuid.UUID]bool, error) {
	orgs, err := orgIDs(ctx)
	if err != nil {
		return 0, nil, err
	}
	keep, unlimited := defaultHistoryDays, map[uuid.UUID]bool{}
	for _, org := range orgs {
		ent, err := entitlement.ForOrg(ctx, org)
		if err != nil {
			// unknown: treat as unlimited, so its clicks are archived (or the month kept), never lost
			slog.Warn("clicks: can't read an organization's plan; keeping its clicks", "org", org, "error", err)
			unlimited[org] = true
			continue
		}
		if entitlement.Unlimited(ent.StatsHistoryDays) {
			unlimited[org] = true
		} else if ent.StatsHistoryDays > keep {
			keep = ent.StatsHistoryDays
		}
	}
	return keep, unlimited, nil
}

func orgIDs(ctx context.Context) ([]uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT id FROM organization")
	if err != nil {
		return nil, fmt.Errorf("failed to list organizations: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

var partitionName = regexp.MustCompile(`^click_event_y(\d{4})m(\d{2})$`)

// Partition is one month of click_event.
type Partition struct {
	Name  string
	Month time.Time
}

// Partitions lists the click_event partitions, oldest first.
func Partitions(ctx context.Context) ([]Partition, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'click_event'::regclass`)
	if err != nil {
		return nil, fmt.Errorf("failed to list click partitions: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []Partition
	for _, name := range names {
		m := partitionName.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if t, err := time.Parse("2006-01", m[1]+"-"+m[2]); err == nil {
			out = append(out, Partition{Name: name, Month: t})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Month.Before(out[j].Month) })
	return out, nil
}

var errNoArchive = errors.New("it holds clicks of organizations whose plan keeps stats without limit, and CLICK_ARCHIVE is not set")

// archived is one organization's written, verified archive file of a month.
type archived struct {
	id       uuid.UUID
	org      uuid.UUID
	location string
	clicks   int64
	exits    int64
	sha256   string
	bytes    int64
}

// exitPartition is the exit_event partition of a click_event partition's month, sanitized, or "" when the
// month has none (it was created before migration 0048).
func exitPartition(ctx context.Context, clickName string) (string, error) {
	name := "exit_event" + strings.TrimPrefix(clickName, "click_event")
	conn, err := db.Get(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Release()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists); err != nil {
		return "", fmt.Errorf("failed to look up %s: %w", name, err)
	}
	if !exists {
		return "", nil
	}
	return pgx.Identifier{name}.Sanitize(), nil
}

// dropMonth archives the month's clicks of the unlimited organizations, then, in one transaction, re-checks
// the archived counts, records the files, folds every link's clicks into archived_clicks and drops the
// partition. Returns the number of archive files.
func dropMonth(ctx context.Context, store audit.Store, p Partition, unlimited map[uuid.UUID]bool) (int, error) {
	if !partitionName.MatchString(p.Name) {
		return 0, fmt.Errorf("not a click partition: %q", p.Name)
	}
	ident := pgx.Identifier{p.Name}.Sanitize()
	exitIdent, err := exitPartition(ctx, p.Name)
	if err != nil {
		return 0, err
	}

	orgs, err := monthOrgs(ctx, ident, exitIdent)
	if err != nil {
		return 0, err
	}
	var toArchive []uuid.UUID
	for _, o := range orgs {
		if unlimited[o] {
			toArchive = append(toArchive, o)
		}
	}
	if len(toArchive) > 0 && store == nil {
		return 0, errNoArchive
	}
	var files []archived
	for _, org := range toArchive {
		f, err := archiveOrgMonth(ctx, store, ident, exitIdent, p.Month, org)
		if err != nil {
			return 0, err
		}
		files = append(files, f)
	}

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
	locked := ident
	if exitIdent != "" {
		locked += ", " + exitIdent
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE "+locked+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return 0, err
	}
	month := p.Month.Format(time.DateOnly)
	for _, f := range files {
		var n int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+ident+" WHERE org_id = $1", f.org).Scan(&n); err != nil {
			return 0, err
		}
		if n != f.clicks {
			return 0, fmt.Errorf("organization %s's clicks changed while they were archived (%d rows, %d written); retrying next run", f.org, n, f.clicks)
		}
		if exitIdent != "" {
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+exitIdent+" WHERE org_id = $1", f.org).Scan(&n); err != nil {
				return 0, err
			}
			if n != f.exits {
				return 0, fmt.Errorf("organization %s's exits changed while they were archived (%d rows, %d written); retrying next run", f.org, n, f.exits)
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO click_archive (id, month, org_id, location, clicks, exits, sha256, bytes)
			VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (month, org_id) DO UPDATE SET location = EXCLUDED.location, clicks = EXCLUDED.clicks,
				exits = EXCLUDED.exits, sha256 = EXCLUDED.sha256, bytes = EXCLUDED.bytes, created_at = now()`,
			f.id, month, f.org, f.location, f.clicks, f.exits, f.sha256, f.bytes); err != nil {
			return 0, fmt.Errorf("failed to record archive file: %w", err)
		}
	}
	// bots apart, so total limits and lifetime totals keep counting humans only
	if _, err := tx.Exec(ctx, `UPDATE shorturl s SET archived_clicks = s.archived_clicks + m.n,
			archived_bot_clicks = s.archived_bot_clicks + m.bots
		FROM (SELECT key, count(*) AS n, count(*) FILTER (WHERE bot) AS bots FROM `+ident+` GROUP BY key) m
		WHERE s.key = m.key`); err != nil {
		return 0, fmt.Errorf("failed to fold the month's clicks: %w", err)
	}
	if _, err := tx.Exec(ctx, "DROP TABLE "+locked); err != nil {
		return 0, fmt.Errorf("failed to drop partition %s: %w", p.Name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	slog.Info("clicks: month dropped", "month", p.Month.Format("2006-01"), "archiveFiles", len(files))
	return len(files), nil
}

func monthOrgs(ctx context.Context, ident, exitIdent string) ([]uuid.UUID, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	sql := "SELECT DISTINCT org_id FROM " + ident + " WHERE org_id IS NOT NULL"
	if exitIdent != "" {
		sql += " UNION SELECT org_id FROM " + exitIdent + " WHERE org_id IS NOT NULL"
	}
	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("failed to list the month's organizations: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// ArchivedClick is one line of an archive file: a click (Key set), or an exit row (Exit set, Key empty).
type ArchivedClick struct {
	TS          time.Time `json:"ts"`
	Key         string    `json:"key"`
	Bot         bool      `json:"bot,omitempty"`
	Country     string    `json:"country"`
	Referrer    string    `json:"referrer"`
	Device      string    `json:"device"`
	OS          string    `json:"os"`
	Browser     string    `json:"browser"`
	QR          *string   `json:"qr,omitempty"`
	Ref         *string   `json:"ref,omitempty"`
	UTMSource   *string   `json:"utmSource,omitempty"`
	UTMMedium   *string   `json:"utmMedium,omitempty"`
	UTMCampaign *string   `json:"utmCampaign,omitempty"`
	// flows (docs/FLOWS.md)
	ToRouter   *uuid.UUID `json:"toRouter,omitempty"`
	ToPage     *uuid.UUID `json:"toPage,omitempty"`
	FromRouter *uuid.UUID `json:"fromRouter,omitempty"`
	FromPage   *uuid.UUID `json:"fromPage,omitempty"`
	// Exit is an exit_event row (the line's TS is its time).
	Exit *ArchivedExit `json:"exit,omitempty"`
}

// ArchivedExit is an exit_event row in an archive file.
type ArchivedExit struct {
	SrcKind  string    `json:"srcKind"`
	SrcID    uuid.UUID `json:"srcId"`
	ExitKind string    `json:"exitKind"`
	ExitID   string    `json:"exitId"`
	Label    *string   `json:"label,omitempty"`
}

// ArchiveKey is the file of one organization's month inside the store.
func ArchiveKey(month time.Time, org uuid.UUID) string {
	return fmt.Sprintf("clicks/%04d/%02d/org-%s.jsonl.gz", month.Year(), int(month.Month()), org)
}

type countingHash struct {
	w io.Writer
	h io.Writer
	n int64
}

func (c *countingHash) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	_, _ = c.h.Write(p[:n])
	return n, err
}

// archiveOrgMonth writes one organization's clicks and exits of a month to a gzip JSON Lines temp file,
// stores it, reads it back and verifies the line counts and SHA-256.
func archiveOrgMonth(ctx context.Context, store audit.Store, ident, exitIdent string, month time.Time, org uuid.UUID) (archived, error) {
	key := ArchiveKey(month, org)
	f := archived{org: org, location: store.Location(key)}
	id, err := uuid.NewV7()
	if err != nil {
		return f, err
	}
	f.id = id

	tmp, err := os.CreateTemp("", "click-archive-*.jsonl.gz")
	if err != nil {
		return f, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }()
	h := sha256.New()
	cw := &countingHash{w: tmp, h: h}
	gz := gzip.NewWriter(cw)
	enc := json.NewEncoder(gz)
	enc.SetEscapeHTML(false)

	conn, err := db.Get(ctx)
	if err != nil {
		return f, err
	}
	rows, err := conn.Query(ctx, `SELECT ts, key, bot, country, referrer, device, os, browser, qr, ref, utm_source, utm_medium, utm_campaign,
		to_router, to_page, from_router, from_page
		FROM `+ident+` WHERE org_id = $1 ORDER BY ts, key`, org)
	if err != nil {
		conn.Release()
		return f, fmt.Errorf("failed to read %s: %w", key, err)
	}
	for rows.Next() {
		var c ArchivedClick
		if err := rows.Scan(&c.TS, &c.Key, &c.Bot, &c.Country, &c.Referrer, &c.Device, &c.OS, &c.Browser,
			&c.QR, &c.Ref, &c.UTMSource, &c.UTMMedium, &c.UTMCampaign, &c.ToRouter, &c.ToPage, &c.FromRouter, &c.FromPage); err != nil {
			rows.Close()
			conn.Release()
			return f, err
		}
		c.TS = c.TS.UTC()
		if err := enc.Encode(c); err != nil {
			rows.Close()
			conn.Release()
			return f, err
		}
		f.clicks++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		conn.Release()
		return f, err
	}
	if exitIdent != "" {
		if err := archiveExits(ctx, conn, exitIdent, org, enc, &f); err != nil {
			conn.Release()
			return f, fmt.Errorf("failed to archive the exits of %s: %w", key, err)
		}
	}
	conn.Release()
	if err := gz.Close(); err != nil {
		return f, err
	}
	f.bytes = cw.n
	f.sha256 = hex.EncodeToString(h.Sum(nil))
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return f, err
	}
	if err := store.Put(ctx, key, tmp, f.bytes); err != nil {
		return f, fmt.Errorf("failed to store %s: %w", key, err)
	}
	if err := VerifyArchive(ctx, store, key, f.clicks, f.exits, f.sha256); err != nil {
		return f, err
	}
	return f, nil
}

// archiveExits appends one organization's exit rows of a month to an archive file being written.
func archiveExits(ctx context.Context, conn *pgxpool.Conn, exitIdent string, org uuid.UUID, enc *json.Encoder, f *archived) error {
	rows, err := conn.Query(ctx, `SELECT ts, src_kind, src_id, exit_kind, exit_id, label FROM `+exitIdent+` WHERE org_id = $1 ORDER BY ts, src_id`, org)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c ArchivedClick
		e := &ArchivedExit{}
		if err := rows.Scan(&c.TS, &e.SrcKind, &e.SrcID, &e.ExitKind, &e.ExitID, &e.Label); err != nil {
			return err
		}
		c.TS, c.Exit = c.TS.UTC(), e
		if err := enc.Encode(c); err != nil {
			return err
		}
		f.exits++
	}
	return rows.Err()
}

// VerifyArchive reads a stored archive file back and checks its SHA-256 and that it holds `clicks` clicks
// and `exits` exit rows.
func VerifyArchive(ctx context.Context, store audit.Store, key string, clicks, exits int64, sum string) error {
	r, err := store.Open(ctx, key)
	if err != nil {
		return fmt.Errorf("can't read %s back: %w", key, err)
	}
	defer func() { _ = r.Close() }()
	h := sha256.New()
	gz, err := gzip.NewReader(io.TeeReader(r, h))
	if err != nil {
		return fmt.Errorf("%s is not gzip: %w", key, err)
	}
	sc := bufio.NewScanner(gz)
	var n, x int64
	for sc.Scan() {
		var c ArchivedClick
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil || c.TS.IsZero() || (c.Key == "") == (c.Exit == nil) {
			return fmt.Errorf("%s line %d is not a click or an exit", key, n+x+1)
		}
		if c.Exit != nil {
			x++
		} else {
			n++
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	_, _ = io.Copy(h, r)
	if n != clicks || x != exits {
		return fmt.Errorf("%s holds %d clicks and %d exits, %d and %d were written", key, n, x, clicks, exits)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%s SHA-256 %s, expected %s", key, got, sum)
	}
	return nil
}

// RunRetentionLoop runs the click job now and then every interval until ctx is done. Errors are logged.
func RunRetentionLoop(ctx context.Context, cfg RetentionConfig, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if rep, err := RunRetention(ctx, cfg, time.Now()); err != nil {
			slog.Warn("click retention failed", "error", err, "dropped", rep.Dropped, "kept", rep.Kept)
		} else if len(rep.Dropped)+len(rep.Kept) > 0 {
			slog.Info("click retention", "dropped", rep.Dropped, "kept", rep.Kept, "archiveFiles", rep.Files)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
