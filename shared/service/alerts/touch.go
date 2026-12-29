package alerts

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gofrs/uuid"
)

// Instant re-check (docs/INBOX.md, "Instant re-check"): after a user's action changed an organization
// (a link created or cancelled, a campaign deleted, the plan changed…), Touch re-runs the rules for that
// organization in the background, so the alerts the action caused — or cleared — show up within seconds
// instead of at the next periodic run. Touches of one organization within TouchDelay are coalesced into
// one run (a bulk import of 500 links is one run); a touch while its run is going schedules one more run
// after it. Runs are bounded (TouchParallel at a time, TouchTimeout each), failures are logged, and the
// action that touched never waits for or fails because of them.
const (
	TouchDelay    = 3 * time.Second
	TouchTimeout  = 30 * time.Second
	TouchParallel = 4
)

// Toucher debounces per-organization runs. The zero value isn't usable: NewToucher.
type Toucher struct {
	delay, timeout time.Duration
	run            func(ctx context.Context, org uuid.UUID) error
	slots          chan struct{}

	mu       sync.Mutex
	idle     *sync.Cond // signalled when busy drops
	orgs     map[uuid.UUID]*touchState
	busy     int // scheduled or running runs
	flushing int // Flush in progress: new runs start at once
}

type touchState struct {
	timer   *time.Timer // a run is scheduled and hasn't started
	running bool
	again   bool // touched while running: run once more after
}

// NewToucher makes a Toucher that calls run (with a context limited to timeout) at most delay after the
// first touch of an organization, with at most parallel runs at a time.
func NewToucher(delay, timeout time.Duration, parallel int, run func(ctx context.Context, org uuid.UUID) error) *Toucher {
	t := &Toucher{delay: delay, timeout: timeout, run: run, slots: make(chan struct{}, max(parallel, 1)), orgs: map[uuid.UUID]*touchState{}}
	t.idle = sync.NewCond(&t.mu)
	return t
}

// Touch asks for a run for org. It never blocks; uuid.Nil is ignored.
func (t *Toucher) Touch(org uuid.UUID) {
	if org == uuid.Nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.orgs[org]
	if s == nil {
		s = &touchState{}
		t.orgs[org] = s
	}
	switch {
	case s.timer != nil: // already scheduled: coalesced
	case s.running:
		s.again = true
	default:
		t.schedule(org, s)
	}
}

// schedule starts org's timer; t.mu is held.
func (t *Toucher) schedule(org uuid.UUID, s *touchState) {
	t.busy++
	delay := t.delay
	if t.flushing > 0 {
		delay = 0
	}
	s.timer = time.AfterFunc(delay, func() { t.fire(org) })
}

// fire runs org's scheduled run (from its timer, or from Flush after stopping the timer).
func (t *Toucher) fire(org uuid.UUID) {
	t.mu.Lock()
	s := t.orgs[org]
	if s == nil || s.timer == nil || s.running {
		t.mu.Unlock()
		return
	}
	s.timer, s.running = nil, true
	t.mu.Unlock()

	t.slots <- struct{}{}
	t.runOne(org)
	<-t.slots

	t.mu.Lock()
	defer t.mu.Unlock()
	s.running = false
	if s.again {
		s.again = false
		t.schedule(org, s)
	} else {
		delete(t.orgs, org)
	}
	t.busy--
	t.idle.Broadcast()
}

func (t *Toucher) runOne(org uuid.UUID) {
	ctx, cancel := context.WithTimeout(context.Background(), t.timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			slog.Error("instant system alerts panicked", "org", org, "panic", fmt.Sprint(r))
		}
	}()
	if err := t.run(ctx, org); err != nil {
		slog.Warn("instant system alerts failed", "org", org, "error", err)
	}
}

// Flush starts every scheduled run now and waits until no run is scheduled or running (runs asked for
// meanwhile included). For tests and shutdown.
func (t *Toucher) Flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushing++
	defer func() { t.flushing-- }()
	for org, s := range t.orgs {
		if s.timer != nil && s.timer.Stop() {
			go t.fire(org)
		}
	}
	for t.busy > 0 {
		t.idle.Wait()
	}
}

// runOrgLogged is the default run: RunOrg now, logging what changed.
func runOrgLogged(ctx context.Context, org uuid.UUID) error {
	rep, err := RunOrg(ctx, time.Now(), org)
	if err != nil {
		return fmt.Errorf("%w (failed rules: %v)", err, rep.Failed)
	}
	if rep.Raised+rep.Resolved > 0 {
		slog.Info("instant system alerts", "org", org, "raised", rep.Raised, "resolved", rep.Resolved, "reopened", rep.Reopened)
	}
	return nil
}

// Default is the process's Toucher, used by Touch and Flush.
var Default = NewToucher(TouchDelay, TouchTimeout, TouchParallel, runOrgLogged)

// Touch asks Default for a re-check of org's alerts. Register it with orgchange.Handle (server/main.go).
func Touch(org uuid.UUID) { Default.Touch(org) }

// Flush waits for Default's scheduled and running re-checks.
func Flush() { Default.Flush() }
