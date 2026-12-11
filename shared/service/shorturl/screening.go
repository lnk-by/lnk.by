package shorturl

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/urlrisk"
)

// screener runs the URL-risk detector chain over shorten targets, built once from the
// environment: the offline heuristic always; Google Web Risk when its API key is set. With a
// paid reputation detector we add a persistent DB cache (tiered behind memory) so repeat/
// popular targets aren't re-billed; heuristics alone are free to recompute, so memory suffices.
var screener = buildScreener()

func buildScreener() *urlrisk.Checker {
	detectors := []urlrisk.Detector{urlrisk.Heuristic{}}
	mem := urlrisk.NewMemCache(12*time.Hour, 50000)
	var cache urlrisk.Cache = mem
	if wr, ok := urlrisk.NewWebRiskFromEnv(); ok {
		detectors = append(detectors, wr)
		cache = urlrisk.NewTiered(mem, urlrisk.NewDBCache(12*time.Hour))
	}
	return urlrisk.NewChecker(cache, detectors...)
}

// screeningEnabled reports whether target screening runs. On by default; set URL_SCREENING=off
// to disable (e.g. for local testing with odd URLs).
func screeningEnabled() bool {
	return os.Getenv("URL_SCREENING") != "off"
}

func supportContact() string {
	if s := os.Getenv("SUPPORT_EMAIL"); s != "" {
		return s
	}
	return "support@lnk.by"
}

// screenTarget refuses to shorten a target our screening flags as phishing/malware. The
// error is user-facing: it says why and offers an appeal path. We reject at creation (rather
// than warn at redirect) so a known-bad link never lives under our domain — which would get
// the whole domain blocklisted. Protecting our reputation is the point.
func screenTarget(ctx context.Context, target string) error {
	if !screeningEnabled() {
		return nil
	}
	v := screener.Check(ctx, target)
	if !v.Flagged() {
		return nil
	}
	return fmt.Errorf(
		"%w: we can't shorten this link — %s. If you believe this is a mistake, email %s to appeal",
		service.ErrUnsafeURL, v.Reason, supportContact())
}
