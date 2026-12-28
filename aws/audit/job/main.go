// Command job is the scheduled audit-log maintenance lambda (docs/AUDIT.md, "Retention and archive"): an
// EventBridge schedule (rate(1 day)) invokes it, and each invocation runs one audit.RunJob pass, the lambda
// counterpart of the standalone server's audit.RunLoop. It creates audit_log partitions ahead, purges deleted
// organizations' entries and anonymizes deleted users after their grace periods, and archives months past
// AUDIT_RETENTION_MONTHS to AUDIT_ARCHIVE (s3://bucket/prefix/) before dropping them. AUDIT_ARCHIVE unset:
// nothing is archived and nothing is dropped.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/audit"
)

// report is what an invocation returns (and logs).
type report struct {
	PurgedOrgs      int      `json:"purgedOrgs"`
	PurgedEntries   int64    `json:"purgedEntries"`
	AnonymizedUsers int      `json:"anonymizedUsers"`
	Archived        []string `json:"archived"`
	Failed          []string `json:"failed"`
	ArchiveFiles    int      `json:"archiveFiles"`
}

func job(ctx context.Context) (report, error) {
	cfg, err := audit.ConfigFromEnv(ctx)
	if err != nil {
		slog.Error("audit job: bad configuration", "error", err)
		return report{}, err
	}
	if cfg.Store == nil {
		slog.Warn("audit: AUDIT_ARCHIVE is not set; months past the retention are kept, not archived")
	}
	rep, err := audit.RunJob(ctx, cfg, time.Now())
	out := report{
		PurgedOrgs: rep.PurgedOrgs, PurgedEntries: rep.PurgedEntries, AnonymizedUsers: rep.AnonymizedUsers,
		Archived: rep.Archive.Archived, Failed: rep.Archive.Failed, ArchiveFiles: rep.Archive.Files,
	}
	if err != nil {
		slog.Error("audit job failed", "error", err, "report", out)
		return out, err
	}
	slog.Info("audit job", "report", out)
	return out, nil
}

func main() {
	adapter.LambdaMain(job)
}
