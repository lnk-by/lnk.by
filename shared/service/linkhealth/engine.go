package linkhealth

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/settings"
)

// Engine runs checker rounds on one node: claim due targets, check them with bounded concurrency and one
// request at a time per host (with a minimum gap), save the results, refresh the affected links.
type Engine struct {
	Cfg     Config
	Checker *Checker
	Node    string // claimed_by: identifies this node in health_target

	mu      sync.Mutex
	lastHit map[string]time.Time // per host: when this node last sent it a request (politeness across rounds)
}

// NewEngine builds an engine with the guarded checker. Loopback and private addresses are reachable only when
// the platform allows internal link targets (url.internal_targets).
func NewEngine(ctx context.Context, cfg Config) *Engine {
	return &Engine{
		Cfg:     cfg,
		Checker: NewChecker(CheckerOptions{Timeout: cfg.Timeout, AllowInternal: settings.Bool(ctx, settings.KeyURLInternalTargets)}),
		Node:    nodeID(),
	}
}

func nodeID() string {
	h, _ := os.Hostname()
	return fmt.Sprintf("%s/%d/%s", h, os.Getpid(), uuid.Must(uuid.NewV4()).String()[:8])
}

// RoundSummary counts one round.
type RoundSummary struct {
	Checked     int `json:"checked"`
	Failed      int `json:"failed"`      // checks that found a problem
	Changes     int `json:"changes"`     // targets whose confirmed state changed
	LinkChanges int `json:"linkChanges"` // links whose status changed
}

// Round runs one claim → check → save pass. It returns after every claimed target was checked.
func (e *Engine) Round(ctx context.Context) (RoundSummary, error) {
	var sum RoundSummary
	rules := RulesFromSettings(ctx)
	targets, err := claim(ctx, e.Node, max(e.Cfg.Batch, 1), rules.URLCapPerHost)
	if err != nil || len(targets) == 0 {
		return sum, err
	}
	results := e.checkAll(ctx, targets)
	sum.Checked = len(results)
	for _, r := range results {
		if !r.OK() {
			sum.Failed++
		}
	}
	changes, err := save(context.WithoutCancel(ctx), results, e.Cfg.Thresholds, time.Now())
	if err != nil {
		return sum, err
	}
	sum.Changes = len(changes)
	if len(changes) == 0 {
		return sum, nil
	}
	keys, err := affectedKeys(ctx, changes)
	if err != nil {
		return sum, err
	}
	if len(keys) > 0 {
		lc, err := refreshLinks(context.WithoutCancel(ctx), keys)
		if err != nil {
			return sum, err
		}
		sum.LinkChanges = len(lc)
	}
	return sum, nil
}

// checkAll checks the targets: one goroutine per host, its targets in turn with at least HostSpacing between two
// requests; at most Concurrency checks in flight overall.
func (e *Engine) checkAll(ctx context.Context, targets []target) map[*target]Result {
	byHost := map[string][]*target{}
	var order []string
	for i := range targets {
		t := &targets[i]
		if _, ok := byHost[t.Host]; !ok {
			order = append(order, t.Host)
		}
		byHost[t.Host] = append(byHost[t.Host], t)
	}
	sem := make(chan struct{}, max(e.Cfg.Concurrency, 1))
	results := make(map[*target]Result, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, h := range order {
		wg.Add(1)
		go func(host string, ts []*target) {
			defer wg.Done()
			for _, t := range ts {
				if ctx.Err() != nil {
					return
				}
				e.wait(ctx, host)
				sem <- struct{}{}
				r := e.Checker.Check(ctx, t.Kind, t.URL)
				<-sem
				mu.Lock()
				results[t] = r
				mu.Unlock()
			}
		}(h, byHost[h])
	}
	wg.Wait()
	return results
}

// wait holds a request to host until HostSpacing has passed since this node's previous one, then records it.
func (e *Engine) wait(ctx context.Context, host string) {
	e.mu.Lock()
	if e.lastHit == nil {
		e.lastHit = map[string]time.Time{}
	}
	next := e.lastHit[host].Add(e.Cfg.HostSpacing)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	e.lastHit[host] = next
	if len(e.lastHit) > 10000 { // forget hosts not seen for a while
		for h, at := range e.lastHit {
			if now.Sub(at) > time.Minute {
				delete(e.lastHit, h)
			}
		}
	}
	e.mu.Unlock()
	if d := time.Until(next); d > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
}

// touch is the reconcile trigger of a running loop (Touch); nil when none runs on this node.
var (
	touchMu sync.Mutex
	touchCh chan struct{}
)

// Touch asks the running loop (if any) for a reconcile soon: a user changed slots, a link's backups or a link on
// a monitored host. It never blocks; without a loop on this node it does nothing (the next scheduled run does it).
func Touch() {
	touchMu.Lock()
	ch := touchCh
	touchMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- struct{}{}:
	default:
	}
}

// touchDebounce is how long the loop waits after a Touch for more of them before reconciling; touchMinGap is
// the least time between two reconciles a Touch causes (busy platforms change links all the time).
var (
	touchDebounce = 2 * time.Second
	touchMinGap   = 10 * time.Second
)

// RunLoop runs the checker until ctx is done: a reconcile now and every ReconcileInterval (or soon after a
// Touch), and a round every Tick — more right away while rounds come back full.
func (e *Engine) RunLoop(ctx context.Context) {
	ch := make(chan struct{}, 1)
	touchMu.Lock()
	touchCh = ch
	touchMu.Unlock()
	defer func() {
		touchMu.Lock()
		touchCh = nil
		touchMu.Unlock()
	}()
	tick := time.NewTicker(e.Cfg.Tick)
	defer tick.Stop()
	var lastReconcile time.Time // zero: reconcile at once
	pending := false
	for {
		if (pending && time.Since(lastReconcile) >= touchMinGap) || time.Since(lastReconcile) >= e.Cfg.ReconcileInterval {
			if sum, err := Reconcile(ctx, time.Now()); err != nil {
				slog.Warn("link health reconcile failed", "error", err)
			} else if !sum.Skipped {
				slog.Debug("link health reconcile", "summary", sum)
			}
			lastReconcile, pending = time.Now(), false
		}
		for i := 0; i < 10 && ctx.Err() == nil; i++ {
			sum, err := e.Round(ctx)
			if err != nil {
				slog.Warn("link health round failed", "error", err)
				break
			}
			if sum.Changes > 0 {
				slog.Info("link health", "checked", sum.Checked, "failed", sum.Failed, "changes", sum.Changes, "links", sum.LinkChanges)
			}
			if sum.Checked < e.Cfg.Batch {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-ch:
			select {
			case <-ctx.Done():
				return
			case <-time.After(touchDebounce):
			}
			pending = true
		}
	}
}

// RunOnce is one scheduled invocation (the AWS lambda): a reconcile, then rounds until nothing is due or the
// deadline is near.
func (e *Engine) RunOnce(ctx context.Context) (ReconcileSummary, RoundSummary, error) {
	rec, err := Reconcile(ctx, time.Now())
	if err != nil {
		return rec, RoundSummary{}, err
	}
	var total RoundSummary
	for ctx.Err() == nil {
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < e.Cfg.Timeout*2 {
			break
		}
		sum, err := e.Round(ctx)
		total.Checked += sum.Checked
		total.Failed += sum.Failed
		total.Changes += sum.Changes
		total.LinkChanges += sum.LinkChanges
		if err != nil {
			return rec, total, err
		}
		if sum.Checked == 0 {
			break
		}
	}
	return rec, total, nil
}
