// Command retention is the scheduled click job lambda (docs/CLICK_EVENTS.md, "Operations"): an
// EventBridge schedule (rate(1 day)) invokes it, and each invocation runs one stats.RunRetention pass,
// the lambda counterpart of the standalone server's RunRetentionLoop. It creates click_event partitions
// ahead, folds months past the longest plan history into the links' lifetime totals, archives the clicks of
// plans that keep stats without limit to CLICK_ARCHIVE (s3://bucket/prefix/; unset: those months are kept)
// before dropping them, wipes expired visitor secrets and deletes flagged-attempt events past their 400 days
// (docs/FRAUD_EVENTS.md).
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/stats"
)

// report is what an invocation returns (and logs).
type report struct {
	Dropped      []string `json:"dropped"`
	Kept         []string `json:"kept"`
	ArchiveFiles int      `json:"archiveFiles"`
}

func retention(ctx context.Context) (report, error) {
	cfg, err := stats.RetentionConfigFromEnv(ctx)
	if err != nil {
		slog.Error("click retention: bad configuration", "error", err)
		return report{}, err
	}
	rep, err := stats.RunRetention(ctx, cfg, time.Now())
	out := report{Dropped: rep.Dropped, Kept: rep.Kept, ArchiveFiles: rep.Files}
	if err != nil {
		slog.Error("click retention failed", "error", err, "report", out)
		return out, err
	}
	slog.Info("click retention", "report", out)
	return out, nil
}

func main() {
	adapter.LambdaMain(retention)
}
