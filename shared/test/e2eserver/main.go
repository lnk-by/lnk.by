// Command e2eserver runs the application for the browser tests (web/e2e, `make e2e`): a throwaway
// embedded Postgres with the schema applied, and the real server binary in front of it serving the
// built web app on one origin. It prints "e2eserver: ready" once the server answers, and on SIGINT or
// SIGTERM stops the server, then the database, and removes the database's files.
//
// The server gets a fixed, self-contained configuration (local password auth, log mailer so signup
// needs no email, background loops off, no GeoIP database, test-only edge geo headers) and does not read server/.env: a developer's local settings
// must not change what the tests see.
//
//	go build -o bin/server ./server
//	go run ./shared/test/e2eserver -server bin/server -ui web/dist -port 8089
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	testdb "github.com/lnk.by/shared/test/db"
)

// The edge geo headers the test server trusts (web/e2e sends them with a visit to place the click).
const (
	EdgeCountryHeader = "X-E2E-Country"
	EdgeRegionHeader  = "X-E2E-Region"
	EdgeCityHeader    = "X-E2E-City"
)

// SuperadminEmail is the account the browser tests sign up as when they need the superadmin console.
const SuperadminEmail = "e2e-admin@example.test"

func main() {
	server := flag.String("server", "bin/server", "the server binary")
	ui := flag.String("ui", "web/dist", "the built web app (vite build output)")
	dir := flag.String("dir", "server", "the server's working directory (it serves ../ui, ../landingpages from there)")
	port := flag.Int("port", 8089, "the port to serve on")
	flag.Parse()
	if err := run(*server, *ui, *dir, *port); err != nil {
		log.Fatalf("e2eserver: %v", err)
	}
}

func run(server, ui, dir string, port int) error {
	server, err := filepath.Abs(server)
	if err != nil {
		return err
	}
	if ui, err = filepath.Abs(ui); err != nil {
		return err
	}
	for _, f := range []string{server, filepath.Join(ui, "index.html")} {
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("%w (build it first: make e2e does)", err)
		}
	}

	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL, stopDB := testdb.StartWithURL(context.Background())
	defer stopDB()

	base := fmt.Sprintf("http://localhost:%d", port)
	cmd := exec.Command(server)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(),
		"ENV_FILE=off",
		"PORT="+fmt.Sprint(port),
		"SERVE_UI="+ui,
		"APP_BASE_URL="+base,
		"DB_URL="+dbURL, "DB_USER=test", "DB_PASSWORD=test",
		"AUTH_MODE=local",
		"SESSION_SECRET=e2e-session-secret-not-for-production",
		"MAIL_TRANSPORT=log", "REQUIRE_EMAIL_VERIFICATION=false",
		"SUPERADMIN_EMAILS="+SuperadminEmail,
		"PAYMENT_PROVIDER=", "BILLING_LIVE=false",
		"ANTHROPIC_API_KEY=", "GOOGLE_WEB_RISK_API_KEY=",
		"STATS_PURGE_INTERVAL=off", "BILLING_RENEWAL_INTERVAL=off", "ALERTS_INTERVAL=off",
		"REQUESTS_INTERVAL=off", "PREVIEW_REFRESH_INTERVAL=off", "AUDIT_JOB_INTERVAL=off",
		// no GeoIP database whatever lies in the server's directory: the Analytics tests see the "no cities on
		// this server" state. A click's place comes only from the test's own edge geo headers (as a CDN would
		// pass it), so a test can click "from" a city; a click without them is UNKNOWN.
		"GEOIP_DB="+filepath.Join(os.TempDir(), "e2e-no-geoip", "none.mmdb"), "GEOIP_RELOAD=off", "GEO_CITY=on",
		"GEO_COUNTRY_HEADER="+EdgeCountryHeader, "GEO_REGION_HEADER="+EdgeRegionHeader, "GEO_CITY_HEADER="+EdgeCityHeader,
		// link health (web/e2e/link-health.spec.ts): fast rounds and one failure to go down, and internal
		// targets allowed, so the checker can check this very server (a link to a missing page on it) and
		// never the internet. Only organizations with monitoring slots are checked.
		"URL_INTERNAL_TARGETS=on", "HEALTH_CHECKS=on", "HEALTH_TICK=1s", "HEALTH_RECONCILE_INTERVAL=2s",
		"HEALTH_HOST_SPACING=0s", "HEALTH_TIMEOUT=5s", "HEALTH_FAIL_THRESHOLD=1", "HEALTH_RECOVER_THRESHOLD=1",
		"HEALTH_RETRY_SECONDS=1",
		"GIN_MODE=release",
	)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start the server: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	if err := waitReady(sig, exited, base); err != nil {
		_ = cmd.Process.Kill()
		return err
	}
	fmt.Println("e2eserver: ready on", base)

	select {
	case err := <-exited:
		return fmt.Errorf("the server stopped: %w", err)
	case <-sig.Done():
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-exited:
		if err != nil {
			log.Printf("e2eserver: the server exited: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
	}
	return nil
}

// waitReady polls the server's public config endpoint until it answers.
func waitReady(sig context.Context, exited <-chan error, base string) error {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("the server stopped while starting: %w", err)
		case <-sig.Done():
			return errors.New("interrupted while starting")
		case <-time.After(200 * time.Millisecond):
		}
		resp, err := http.Get(base + "/config")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	return errors.New("the server did not answer within 60s")
}
