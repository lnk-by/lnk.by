package audit

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
)

// The audit job: keep partitions ahead, purge deleted organizations and anonymize deleted users after their
// grace period, archive and drop months past the retention. The server runs it on a timer
// (AUDIT_JOB_INTERVAL); server/cmd/audit-archive runs it once (cron, a scheduled task).

// Config is the job's configuration (from the environment, see ConfigFromEnv).
type Config struct {
	RetentionMonths int   // AUDIT_RETENTION_MONTHS, default 13
	DeletedOrgDays  int   // AUDIT_DELETED_ORG_DAYS, default 90
	DeletedUserDays int   // AUDIT_DELETED_USER_DAYS, default 90
	Store           Store // AUDIT_ARCHIVE; nil = archiving off (nothing is dropped)
	AheadMonths     int   // partitions created ahead, default 2
}

// ConfigFromEnv reads the job's configuration.
func ConfigFromEnv(ctx context.Context) (Config, error) {
	c := Config{RetentionMonths: 13, DeletedOrgDays: 90, DeletedUserDays: 90, AheadMonths: 2}
	for name, dst := range map[string]*int{
		"AUDIT_RETENTION_MONTHS":  &c.RetentionMonths,
		"AUDIT_DELETED_ORG_DAYS":  &c.DeletedOrgDays,
		"AUDIT_DELETED_USER_DAYS": &c.DeletedUserDays,
	} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return c, fmt.Errorf("%s must be a positive number: %q", name, v)
			}
			*dst = n
		}
	}
	store, err := ParseStore(ctx, os.Getenv("AUDIT_ARCHIVE"))
	if err != nil {
		return c, err
	}
	c.Store = store
	return c, nil
}

// JobReport says what one run did.
type JobReport struct {
	PurgedOrgs      int
	PurgedEntries   int64
	AnonymizedUsers int
	Archive         ArchiveReport
}

// RunJob runs every maintenance step once. Steps are independent: one failing doesn't stop the others.
func RunJob(ctx context.Context, cfg Config, at time.Time) (JobReport, error) {
	ctx = WithSystem(ctx, "audit")
	var rep JobReport
	var errs []string
	if err := EnsurePartitions(ctx, cfg.AheadMonths); err != nil {
		errs = append(errs, err.Error())
	}
	if n, rows, err := PurgeDeletedOrgs(ctx, at.AddDate(0, 0, -cfg.DeletedOrgDays)); err != nil {
		errs = append(errs, err.Error())
	} else {
		rep.PurgedOrgs, rep.PurgedEntries = n, rows
	}
	if n, err := AnonymizeDeletedUsers(ctx, at.AddDate(0, 0, -cfg.DeletedUserDays)); err != nil {
		errs = append(errs, err.Error())
	} else {
		rep.AnonymizedUsers = n
	}
	ar, err := ArchiveExpired(ctx, cfg.Store, cfg.RetentionMonths, at)
	rep.Archive = ar
	if err != nil {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return rep, fmt.Errorf("audit job: %s", strings.Join(errs, "; "))
	}
	return rep, nil
}

// RunLoop runs the job now and then every interval until ctx ends.
func RunLoop(ctx context.Context, cfg Config, interval time.Duration) {
	if cfg.Store == nil {
		slog.Warn("audit: AUDIT_ARCHIVE is not set; months past the retention are kept, not archived")
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if rep, err := RunJob(ctx, cfg, time.Now()); err != nil {
			slog.Error("audit job failed", "error", err)
		} else if rep.PurgedOrgs+rep.AnonymizedUsers+len(rep.Archive.Archived) > 0 {
			slog.Info("audit job", "purgedOrgs", rep.PurgedOrgs, "purgedEntries", rep.PurgedEntries,
				"anonymizedUsers", rep.AnonymizedUsers, "archivedMonths", rep.Archive.Archived)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PurgeDeletedOrgs removes, from the live partitions, the entries of organizations deleted before `before`
// (the grace period). The org.deleted entry itself is platform-level and stays. Returns organizations
// purged and entries removed.
func PurgeDeletedOrgs(ctx context.Context, before time.Time) (int, int64, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT DISTINCT object_id FROM audit_log
		WHERE action = 'org.deleted' AND object_type = 'organization' AND occurred_at < $1`, before)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to find deleted organizations: %w", err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return 0, 0, err
		}
		if id, err := uuid.FromString(s); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	orgs, total := 0, int64(0)
	for _, id := range ids {
		var exists bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM organization WHERE id = $1)", id).Scan(&exists); err != nil || exists {
			continue // restored or reused id: keep
		}
		var n int64
		if err := conn.QueryRow(ctx, "SELECT audit_purge_org($1)", id).Scan(&n); err != nil {
			return orgs, total, fmt.Errorf("failed to purge organization %s: %w", id, err)
		}
		if n > 0 {
			orgs++
			total += n
		}
	}
	return orgs, total, nil
}

// DeletedUserLabel replaces a deleted user's email in the log.
func DeletedUserLabel(id uuid.UUID) string {
	return "deleted user #" + strings.ReplaceAll(id.String(), "-", "")[:8]
}

// AnonymizeDeletedUsers replaces the email snapshots of users deleted before `before`: accounts with a
// user.deleted entry (and no account left), and accounts whose status is 'deleted'. Returns users touched.
func AnonymizeDeletedUsers(ctx context.Context, before time.Time) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT CAST(CASE WHEN a.object_id ~ '^[0-9a-f-]{36}$' THEN a.object_id END AS uuid) FROM audit_log a
		 WHERE a.action = 'user.deleted' AND a.object_type = 'user' AND a.occurred_at < $1
		   AND a.object_id ~ '^[0-9a-f-]{36}$'
		   AND NOT EXISTS (SELECT 1 FROM customer c WHERE c.id::text = a.object_id AND c.status IS DISTINCT FROM 'deleted')
		UNION
		SELECT id FROM customer WHERE status = 'deleted' AND updated_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("failed to find deleted users: %w", err)
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	users := 0
	for _, id := range ids {
		var n int64
		if err := conn.QueryRow(ctx, "SELECT audit_anonymize_user($1, $2)", id, DeletedUserLabel(id)).Scan(&n); err != nil {
			return users, fmt.Errorf("failed to anonymize user %s: %w", id, err)
		}
		if n > 0 {
			users++
		}
	}
	return users, nil
}
