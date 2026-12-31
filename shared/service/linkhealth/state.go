package linkhealth

import "time"

// State is a target's (or a link's) confirmed health.
type State string

const (
	StateUnknown      State = "unknown"      // not checked yet
	StateUp           State = "up"           //
	StateDown         State = "down"         // confirmed failure with a failover cause
	StateUnverifiable State = "unverifiable" // confirmed 401/403/429: can't tell, never fails over
)

// counters is what confirmation keeps per target.
type counters struct {
	State State
	Cause Cause // why it is down / unverifiable
	Fails int   // consecutive bad checks
	OKs   int   // consecutive good checks
}

// Thresholds of confirmation (docs/LINK_HEALTH.md, "Confirmation").
type Thresholds struct {
	Fail    int           // consecutive bad checks to go down / unverifiable
	Recover int           // consecutive good checks to come back up
	Retry   time.Duration // re-check delay while a change is being confirmed
}

// advance applies one check result to the counters. changed reports a confirmed state change; confirming
// reports that the target should be re-checked after Retry instead of its interval (a change is pending).
func advance(c counters, r Result, t Thresholds) (next counters, changed, confirming bool) {
	next = c
	if r.OK() {
		next.Fails, next.OKs = 0, c.OKs+1
		switch {
		case c.State == StateUp:
		case c.State == StateUnknown || next.OKs >= t.Recover:
			next.State, next.Cause, changed = StateUp, CauseNone, true
		default:
			confirming = true
		}
		return next, changed, confirming
	}
	next.OKs, next.Fails = 0, c.Fails+1
	want, cause := StateDown, r.Cause
	if !r.Cause.Failover() {
		want = StateUnverifiable
	}
	switch {
	case c.State == want:
		next.Cause = cause // still down: the latest cause
	case next.Fails >= t.Fail:
		next.State, next.Cause, changed = want, cause, true
	default:
		confirming = true
	}
	return next, changed, confirming
}
