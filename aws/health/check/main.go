// Command check is the scheduled link-health lambda (docs/LINK_HEALTH.md): an EventBridge schedule
// (rate(1 minute)) invokes it, and each invocation reconciles the targets and runs check rounds until
// nothing is due (or the invocation's deadline comes) — the lambda counterpart of the standalone server's
// linkhealth RunLoop. Concurrent invocations share the work (FOR UPDATE SKIP LOCKED). HEALTH_* tune it like
// the server (server/.env.example); HEALTH_CHECKS does not apply (the schedule is the switch).
package main

import (
	"context"
	"log/slog"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/linkhealth"
)

type summary struct {
	Reconcile linkhealth.ReconcileSummary `json:"reconcile"`
	Round     linkhealth.RoundSummary     `json:"round"`
}

func check(ctx context.Context) (summary, error) {
	cfg, err := linkhealth.ConfigFromEnv()
	if err != nil {
		slog.Error("link health: bad configuration", "error", err)
		return summary{}, err
	}
	rec, round, err := linkhealth.NewEngine(ctx, cfg).RunOnce(ctx)
	sum := summary{Reconcile: rec, Round: round}
	if err != nil {
		slog.Error("link health failed", "error", err, "summary", sum)
		return sum, err
	}
	slog.Info("link health", "summary", sum)
	return sum, nil
}

func main() {
	adapter.LambdaMain(check)
}
