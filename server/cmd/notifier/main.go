// Command notifier delivers notifications (webhooks, Slack, Teams, Telegram, Discord) as its own
// process. The API servers publish into the notify outbox in the shared database; run them with
// NOTIFY_WORKER=off and run one or more of these instead (workers share the queue safely: rows are
// claimed with SELECT … FOR UPDATE SKIP LOCKED). See docs/NOTIFICATIONS.md.
//
// Run it from the server directory, with the same environment the server uses (it loads .env the
// same way):
//
//	cd server && go run ./cmd/notifier
package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/joho/godotenv"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/notify"
)

func main() {
	if err := godotenv.Load(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Error("failed to load .env", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := db.InitFromEnvironment(ctx); err != nil {
		slog.Error("failed to init DB", "error", err)
		os.Exit(1)
	}
	slog.Info("notifier started")
	notify.Run(ctx) // returns after the round in progress once SIGINT/SIGTERM arrives
	slog.Info("notifier stopped")
}
