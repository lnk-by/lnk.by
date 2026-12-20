// Lambda notify/drain delivers notifications on AWS: an EventBridge schedule (every minute) invokes
// it, and it works the notify outbox and delivery queue until nothing is due, or until shortly before
// the lambda's own timeout. It must reach the internet (webhook and chat targets): in a VPC that
// needs a NAT gateway. See docs/NOTIFICATIONS.md.
package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/lnk.by/aws/adapter"
	"github.com/lnk.by/shared/service/notify"
)

// reserve is left before the lambda's deadline so the last round's sends (15s each at most) can
// finish and be recorded; deploy it with a 60s timeout. A shorter timeout keeps a third in reserve.
const reserve = 20 * time.Second

func drain(ctx context.Context) error {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		keep := min(reserve, time.Until(deadline)/3)
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-keep))
		defer cancel()
	}
	n, err := notify.DrainOnce(ctx)
	if err != nil {
		slog.Error("notification drain failed", "handled", n, "error", err)
		return err
	}
	slog.Info("notification drain", "handled", n)
	return nil
}

func main() {
	adapter.LambdaMain(drain)
}
