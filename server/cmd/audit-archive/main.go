// Command audit-archive runs the audit-log maintenance job once (docs/AUDIT.md): it creates the coming
// months' partitions, purges deleted organizations' entries and anonymizes deleted users after their grace
// periods, and archives every month older than AUDIT_RETENTION_MONTHS to AUDIT_ARCHIVE (gzip JSON Lines,
// verified) before dropping its partition. Without AUDIT_ARCHIVE nothing is dropped.
//
// For deployments without the server's own timer (AUDIT_JOB_INTERVAL), e.g. the AWS lambdas: run it from
// cron or a scheduled task with the server's environment. It exits non-zero when any step failed (the
// failed months are kept and retried on the next run).
//
//	cd server && go run ./cmd/audit-archive
package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/joho/godotenv"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/audit"
)

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Error("failed to load .env", "error", err)
		os.Exit(1)
	}
	ctx := context.Background()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("failed to init DB", "error", err)
		os.Exit(1)
	}
	cfg, err := audit.ConfigFromEnv(ctx)
	if err != nil {
		slog.Error("invalid audit configuration", "error", err)
		os.Exit(1)
	}
	if cfg.Store == nil {
		slog.Warn("AUDIT_ARCHIVE is not set: months past the retention are kept, not archived")
	}
	rep, err := audit.RunJob(ctx, cfg, time.Now())
	slog.Info("audit job done", "archivedMonths", rep.Archive.Archived, "failedMonths", rep.Archive.Failed, "files", rep.Archive.Files,
		"purgedOrgs", rep.PurgedOrgs, "purgedEntries", rep.PurgedEntries, "anonymizedUsers", rep.AnonymizedUsers)
	if err != nil {
		slog.Error("audit job failed", "error", err)
		os.Exit(1)
	}
}
