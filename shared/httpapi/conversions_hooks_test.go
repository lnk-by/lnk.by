package httpapi

import (
	"time"

	"github.com/lnk.by/shared/ratelimit"
)

// SetBrowserTrackLimits replaces the browser endpoint's per-IP limit for a test and returns the restore.
func SetBrowserTrackLimits(perIP int) func() {
	prev := browserIPLimiter
	browserIPLimiter = ratelimit.New(perIP, time.Minute)
	return func() { browserIPLimiter = prev }
}
