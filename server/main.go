// Command server runs the application as a standalone HTTP server. It builds the shared
// router (package httpapi) — the same one the AWS API lambda runs — adds static-asset
// serving, and listens on :8080.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"
	"github.com/joho/godotenv"
	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/payment"
	_ "github.com/lnk.by/shared/payment/cardcom"  // registers the Cardcom provider (CARDCOM_* env)
	_ "github.com/lnk.by/shared/payment/paddle"   // registers the Paddle provider (PADDLE_* env)
	_ "github.com/lnk.by/shared/payment/paypal"   // registers the PayPal provider (PAYPAL_* env)
	_ "github.com/lnk.by/shared/payment/tranzila" // registers the Tranzila provider (TRANZILA_* env)
	"github.com/lnk.by/shared/service/alerts"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/billing"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkhealth"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/service/preview"
	"github.com/lnk.by/shared/service/requests"
	"github.com/lnk.by/shared/service/stats"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

// spaHandler makes this one server ALSO serve the built React app (unified deployment); set
// SERVE_UI=<dist dir> to enable, leave it unset for a split deployment (this process API-only).
//
// SPA routes and API routes share paths (/organizations is both a page and GET /organizations), so
// a path list can't tell them apart; the request's intent can. In front of the API router:
//  0. /env-config.js is generated (same-origin API), whatever the dist copy says;
//  1. a file that exists under dir (hashed JS/CSS, favicon) is served as is;
//  2. a browser page load (GET/HEAD with Accept: text/html) gets index.html, so client routes
//     (/login, /auth/callback, a refresh on /organizations) resolve, except for the backend pages
//     the browser does navigate to (spaBypass);
//  3. everything else (API fetches, POSTs, redirects) goes to the API router unchanged.
func spaHandler(api http.Handler, dir string) http.Handler {
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			api.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		// The API is this server's own origin, so the runtime config is always the same. Generate it
		// rather than read dist/env-config.js: every web rebuild resets that file to the default (no
		// apiBase, falling back to the vite-only "/api"), which silently broke the running UI.
		if p == "/env-config.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write([]byte(unifiedEnvConfig))
			return
		}
		if p != "/" {
			if f := filepath.Join(dir, filepath.Clean("/"+p)); fileExists(f) {
				http.ServeFile(w, r, f)
				return
			}
		}
		if acceptsHTML(r) && !bypassesSPA(p) {
			w.Header().Set("Cache-Control", "no-cache") // the shell must pick up new builds
			http.ServeFile(w, r, index)
			return
		}
		api.ServeHTTP(w, r)
	})
}

// unifiedEnvConfig is the SPA's runtime config in unified mode: the API is on the same origin.
const unifiedEnvConfig = "window.__ENV__ = { apiBase: \"\" };\n"

// spaBypass: backend paths a browser navigates to directly (Accept: text/html), which must reach the
// API router rather than the SPA shell: short-link redirects, the OAuth hops, landing pages, the old
// static UI, and the API docs.
var spaBypass = []string{"/go", "/auth/oauth", "/landingpages", "/ui", "/docs", "/openapi.yaml"}

func bypassesSPA(p string) bool {
	for _, pre := range spaBypass {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

func acceptsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// loadEnv loads server/.env into the process environment. It MUST run before anything reads config
// (auth mode, session secret, mailer, …) — godotenv.Load does not override vars already set in the
// real environment, so OS env still wins.
//
// ENV_FILE names another file to load instead; ENV_FILE=off loads none, so the process runs on its
// real environment only (the browser tests' server, which must not pick up a developer's .env).
func loadEnv() error {
	file := os.Getenv("ENV_FILE")
	if file == "off" {
		return nil
	}
	if file == "" {
		file = ".env"
	}
	if err := godotenv.Load(file); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("failed to load .env: %w", err)
		}
		slog.Info(".env file not found, continuing...")
	}
	return nil
}

func initDbConnection() error {
	ctx := context.Background()

	if err := db.InitFromEnvironment(ctx); err != nil {
		return fmt.Errorf("failed to init DB: %w", err)
	}

	initScript := os.Getenv("DB_INIT_SCRIPT")
	if initScript != "" {
		if err := db.RunScript(ctx, initScript); err != nil {
			return fmt.Errorf("failed to run SQL script: %w", err)
		}
	}

	return nil
}

func run() error {
	// Load .env FIRST so AUTH_MODE/SESSION_SECRET/MAIL_* etc. are visible to everything below.
	if err := loadEnv(); err != nil {
		return err
	}

	authenticator, err := auth.FromEnv(context.Background())
	if err != nil {
		return fmt.Errorf("failed to configure authenticator: %w", err)
	}

	// The payment providers: every one whose configuration is present (docs/BILLING.md, "Payment
	// providers"); PAYMENT_PROVIDER names the default (empty = the fake one). With BILLING_LIVE=true a test
	// provider refuses to start, so a production deployment without a live real provider fails here.
	providers, err := payment.BuildRegistry()
	if err != nil {
		return fmt.Errorf("failed to configure the payment providers: %w", err)
	}
	billing.UseRegistry(providers)

	router := httpapi.BuildRouter(authenticator)

	// Static assets are server-only; on AWS they are served from S3/CloudFront. On the
	// dev server, tell browsers not to cache them so edits to the console show up on a
	// normal reload (applies only to routes registered below this point).
	router.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-cache"); c.Next() })
	router.Static("/ui", "../ui")
	router.Static("/landingpages/templates", "../landingpages/templates")
	router.Static("/landingpages/conf", "../landingpages/conf")
	_ = os.MkdirAll("../landingpages/images", 0o755)
	router.Static("/landingpages/images", "../landingpages/images")
	_ = os.MkdirAll("../landingpages/pages", 0o755)
	router.Static("/landingpages/pages", "../landingpages/pages")

	if err := initDbConnection(); err != nil {
		return fmt.Errorf("failed to init DB connnection: %w", err)
	}
	// after the DB connection: it reads the geo rules (a platform setting)
	billing.LogProviderSetup(context.Background())

	// Pick the page store (configuration, uploaded images). On the standalone server the
	// default is the local filesystem under ../landingpages; set PAGE_STORE=s3 to use S3.
	if os.Getenv("PAGE_STORE") == "" && os.Getenv("PAGE_STORE_DIR") == "" {
		_ = os.Setenv("PAGE_STORE_DIR", "..")
	}
	landingpage.InitStoreFromEnv(context.Background())
	// Pages behind a password live in private storage (docs/LINK_PASSWORD.md): move any left behind.
	go httpapi.SyncPagePlacement(context.Background())
	// The GeoIP database (docs/ANALYTICS.md, "Cities"): missing is not fatal, and a new version (from
	// scripts/geoip-download.sh) is picked up while running, every GEOIP_RELOAD (default 5m).
	if err := maxmind.Init(); err != nil {
		slog.Warn("no GeoIP database: clicks are stored without country and city until one is installed (scripts/geoip-download.sh)", "error", err)
	}
	if every, err := maxmind.ReloadInterval(); err != nil {
		return err
	} else if every > 0 {
		go maxmind.Watch(context.Background(), every)
	}

	// The click job, daily: click_event partitions ahead, and months past the longest plan history dropped
	// (folded into lifetime totals; archived to CLICK_ARCHIVE for plans that keep stats without limit).
	// STATS_PURGE_INTERVAL: a Go duration (default 24h); "0" or "off" disables it.
	if every, err := purgeInterval(os.Getenv("STATS_PURGE_INTERVAL")); err != nil {
		return err
	} else if every > 0 {
		cfg, err := stats.RetentionConfigFromEnv(context.Background())
		if err != nil {
			return err
		}
		go stats.RunRetentionLoop(context.Background(), cfg, every)
	}

	// Renew subscriptions whose period has ended and retry failed payments, hourly.
	// BILLING_RENEWAL_INTERVAL: a Go duration (default 1h); "0" or "off" disables it.
	if every, err := loopInterval("BILLING_RENEWAL_INTERVAL", os.Getenv("BILLING_RENEWAL_INTERVAL"), time.Hour, "1h"); err != nil {
		return err
	} else if every > 0 {
		go billing.RunRenewalLoop(context.Background(), every)
	}

	// Rule-based system alerts into the inbox and to system.alert subscriptions (docs/INBOX.md).
	// ALERTS_INTERVAL: a Go duration (default 15m); "0" or "off" disables both. Besides the periodic run, a
	// user's action re-checks its organization within seconds (orgchange → alerts.Touch, debounced).
	// TODO(aws): not scheduled on AWS yet — see docs/AWS_TODO.md.
	alertsOn := false
	if every, err := alertsInterval(os.Getenv("ALERTS_INTERVAL")); err != nil {
		return err
	} else if every > 0 {
		go alerts.RunLoop(context.Background(), every)
		alertsOn = true
	}

	// Link health monitoring and failover (docs/LINK_HEALTH.md): checks monitored hosts and link targets,
	// switches broken links to their backups. Nodes share the work (FOR UPDATE SKIP LOCKED). HEALTH_CHECKS=off
	// disables it; HEALTH_* tune it (server/.env.example).
	healthCfg, err := linkhealth.ConfigFromEnv()
	if err != nil {
		return err
	}
	if healthCfg.Enabled {
		go linkhealth.NewEngine(context.Background(), healthCfg).RunLoop(context.Background())
	}
	// A change to an organization's data re-checks its alerts and (a link on a monitored host, a slot) the
	// monitored targets: both debounced.
	switch {
	case alertsOn && healthCfg.Enabled:
		orgchange.Handle(func(org uuid.UUID) { alerts.Touch(org); linkhealth.Touch() })
	case alertsOn:
		orgchange.Handle(alerts.Touch)
	case healthCfg.Enabled:
		orgchange.Handle(func(uuid.UUID) { linkhealth.Touch() })
	}

	// Requests with threads: expire pending requests after 30 days, delete closed ones after a year
	// (docs/REQUESTS.md). REQUESTS_INTERVAL: a Go duration (default 1h); "0" or "off" disables it.
	if every, err := loopInterval("REQUESTS_INTERVAL", os.Getenv("REQUESTS_INTERVAL"), time.Hour, "1h"); err != nil {
		return err
	} else if every > 0 {
		go requests.RunLoop(context.Background(), every)
	}

	// Re-capture the automatic link previews that are due (docs/LINK_PREVIEW.md, "Automatic refresh").
	// PREVIEW_REFRESH_INTERVAL: a Go duration (default 1h); "0" or "off" disables it.
	// PREVIEW_REFRESH_BATCH: links fetched per run (default 50).
	if every, err := loopInterval("PREVIEW_REFRESH_INTERVAL", os.Getenv("PREVIEW_REFRESH_INTERVAL"), time.Hour, "1h"); err != nil {
		return err
	} else if every > 0 {
		batch, err := previewRefreshBatch(os.Getenv("PREVIEW_REFRESH_BATCH"))
		if err != nil {
			return err
		}
		go preview.RunRefreshLoop(context.Background(), every, batch)
	}
	// Deliver notifications (webhooks, chat) from this process, unless NOTIFY_WORKER=off — then
	// cmd/notifier does it. Stopped gracefully below, after the HTTP server.
	stopNotify, err := notify.StartInProc()
	if err != nil {
		return err
	}
	defer stopNotify()
	// Audit log maintenance (docs/AUDIT.md): partitions ahead, deleted orgs/users after their grace period,
	// archive + drop of months past AUDIT_RETENTION_MONTHS to AUDIT_ARCHIVE. AUDIT_JOB_INTERVAL: a Go
	// duration (default 24h); "0" or "off" disables it (then run cmd/audit-archive from cron).
	if every, err := loopInterval("AUDIT_JOB_INTERVAL", os.Getenv("AUDIT_JOB_INTERVAL"), 24*time.Hour, "24h"); err != nil {
		return err
	} else if every > 0 {
		cfg, err := audit.ConfigFromEnv(context.Background())
		if err != nil {
			return fmt.Errorf("invalid audit configuration: %w", err)
		}
		go audit.RunLoop(context.Background(), cfg, every)
	}

	// Unified deployment: also serve the built React app from SERVE_UI. Unset = split (API only).
	var handler http.Handler = router
	if uiDir := os.Getenv("SERVE_UI"); uiDir != "" {
		handler = spaHandler(router, uiDir)
		slog.Info("serving UI (unified mode)", "dir", uiDir)
	}
	// PORT (default 8080): e.g. to run a second instance next to a dev server.
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{Addr: ":" + port, Handler: handler, ReadHeaderTimeout: 30 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()

	// SIGINT/SIGTERM: finish the requests in flight, then (deferred) the notification round in progress.
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errc:
		return fmt.Errorf("failed to start server: %w", err)
	case <-sig.Done():
	}
	slog.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Warn("HTTP shutdown", "error", err)
	}
	return nil
}

// purgeInterval parses STATS_PURGE_INTERVAL: empty means 24h, "0"/"off" means disabled.
func purgeInterval(v string) (time.Duration, error) {
	return loopInterval("STATS_PURGE_INTERVAL", v, 24*time.Hour, "24h")
}

// previewRefreshBatch parses PREVIEW_REFRESH_BATCH: empty means 50.
func previewRefreshBatch(v string) (int, error) {
	if v == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("PREVIEW_REFRESH_BATCH must be a positive number: %q", v)
	}
	return n, nil
}

// loopInterval parses a background loop's interval env var: empty means def, "0"/"off" disabled.
// defaultAlertsInterval is ALERTS_INTERVAL's default: the periodic run catches what no action touches
// (time passing: links and tokens about to expire, clicks used up, failed renewals).
const defaultAlertsInterval = 15 * time.Minute

func alertsInterval(v string) (time.Duration, error) {
	return loopInterval("ALERTS_INTERVAL", v, defaultAlertsInterval, "15m")
}

func loopInterval(name, v string, def time.Duration, example string) (time.Duration, error) {
	switch v {
	case "":
		return def, nil
	case "0", "off":
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("%s must be a duration of at least 1m (e.g. %s), or off: %q", name, example, v)
	}
	return d, nil
}

func main() {
	if err := run(); err != nil {
		slog.Error("Failed to run server", "error", err.Error())
		os.Exit(1)
	}
}
