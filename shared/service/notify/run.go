package notify

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lnk.by/shared/service/notify/internal/worker"
)

// WorkerMode is how this process delivers notifications (NOTIFY_WORKER).
type WorkerMode string

const (
	WorkerInProc WorkerMode = "inproc" // a goroutine in this process (default)
	WorkerOff    WorkerMode = "off"    // not here: cmd/notifier (or the AWS notifier lambda) delivers
)

// ModeFromEnv reads NOTIFY_WORKER.
func ModeFromEnv() (WorkerMode, error) {
	switch m := WorkerMode(strings.ToLower(strings.TrimSpace(os.Getenv("NOTIFY_WORKER")))); m {
	case "", WorkerInProc:
		return WorkerInProc, nil
	case WorkerOff:
		return WorkerOff, nil
	default:
		return "", fmt.Errorf("NOTIFY_WORKER must be inproc or off, not %q", m)
	}
}

// configFromEnv reads the worker's tuning:
//
//	NOTIFY_POLL_INTERVAL           idle wait between rounds (default 2s)
//	NOTIFY_CLICK_BATCH_WINDOW      how long clicks wait to be batched (default 60s)
//	NOTIFY_CONCURRENCY             parallel sends (default 4)
//	NOTIFY_ALLOW_PRIVATE_TARGETS   true: allow localhost/private targets — development only, never in production
func configFromEnv() worker.Config {
	cfg := worker.Config{
		Poll:        envDuration("NOTIFY_POLL_INTERVAL"),
		ClickWindow: envDuration("NOTIFY_CLICK_BATCH_WINDOW"),
	}
	if n, err := strconv.Atoi(os.Getenv("NOTIFY_CONCURRENCY")); err == nil && n > 0 {
		cfg.Concurrency = n
	}
	if ok, _ := strconv.ParseBool(os.Getenv("NOTIFY_ALLOW_PRIVATE_TARGETS")); ok {
		slog.Warn("NOTIFY_ALLOW_PRIVATE_TARGETS=true: notifications may reach private addresses (development only)")
		cfg.Client = &http.Client{Timeout: 15 * time.Second}
	}
	return cfg
}

func envDuration(name string) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		slog.Warn("ignoring an invalid duration", "env", name, "value", v)
		return 0
	}
	return d
}

var sharedWorker = sync.OnceValue(func() *worker.Worker { return worker.New(configFromEnv()) })

// Run delivers notifications until ctx is cancelled (the in-process worker, cmd/notifier). It returns
// after the round in progress.
func Run(ctx context.Context) {
	sharedWorker().Run(ctx)
}

// DrainOnce works until nothing is left to do now, or ctx ends (the scheduled AWS lambda). It returns
// how many items it handled.
func DrainOnce(ctx context.Context) (int, error) {
	total := 0
	for ctx.Err() == nil {
		n, err := sharedWorker().RunOnce(ctx)
		total += n
		if err != nil || n == 0 {
			return total, err
		}
	}
	return total, nil
}

// StartInProc starts the in-process worker unless NOTIFY_WORKER=off. The returned stop cancels it and
// waits for the round in progress (graceful shutdown).
func StartInProc() (stop func(), err error) {
	mode, err := ModeFromEnv()
	if err != nil {
		return nil, err
	}
	if mode == WorkerOff {
		slog.Info("notification worker off in this process (NOTIFY_WORKER=off)")
		return func() {}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}, nil
}
