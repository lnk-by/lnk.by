package shorturl

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/urlrisk"
)

// screener runs the URL-risk detector chain over shorten targets. The heuristic detector is
// offline and cheap; external reputation detectors (e.g. Google Web Risk) get appended here
// later, gated by their own API-key env vars. Verdicts are cached.
var screener = urlrisk.NewChecker(urlrisk.NewMemCache(12*time.Hour, 50000), urlrisk.Heuristic{})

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
