package alerts

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/notify"
	testdb "github.com/lnk.by/shared/test/db"
)

// counter records the runs of a Toucher per organization.
type counter struct {
	mu   sync.Mutex
	runs map[uuid.UUID]int
}

func (c *counter) of(org uuid.UUID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs[org]
}

func newCounter() *counter { return &counter{runs: map[uuid.UUID]int{}} }

func (c *counter) toucher(delay time.Duration, run func(ctx context.Context, org uuid.UUID) error) *Toucher {
	return NewToucher(delay, time.Second, 2, func(ctx context.Context, org uuid.UUID) error {
		c.mu.Lock()
		c.runs[org]++
		c.mu.Unlock()
		if run != nil {
			return run(ctx, org)
		}
		return nil
	})
}

// Touches of one organization within the delay are one run (a bulk import of 500 links); each
// organization has its own; uuid.Nil is ignored.
func TestTouchCoalesces(t *testing.T) {
	c := newCounter()
	tc := c.toucher(time.Hour, nil) // never fires by itself: Flush starts it
	a, b := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	for range 500 {
		tc.Touch(a)
	}
	tc.Touch(b)
	tc.Touch(uuid.Nil)
	assert.Equal(t, 0, c.of(a), "nothing runs before the delay")
	tc.Flush()
	assert.Equal(t, 1, c.of(a))
	assert.Equal(t, 1, c.of(b))
	tc.Flush()
	assert.Equal(t, 1, c.of(a), "nothing pending: Flush runs nothing")
}

// The delay runs it without Flush.
func TestTouchRunsAfterDelay(t *testing.T) {
	c := newCounter()
	tc := c.toucher(10*time.Millisecond, nil)
	org := uuid.Must(uuid.NewV4())
	tc.Touch(org)
	tc.Touch(org)
	require.Eventually(t, func() bool { return c.of(org) == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 1, c.of(org))
}

// A touch during the run asks for exactly one more run after it (the run may have read the old state).
func TestTouchDuringRun(t *testing.T) {
	c := newCounter()
	started, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	tc := c.toucher(time.Millisecond, func(context.Context, uuid.UUID) error {
		if first.CompareAndSwap(false, true) {
			close(started)
			<-release
		}
		return nil
	})
	org := uuid.Must(uuid.NewV4())
	tc.Touch(org)
	<-started
	for range 10 {
		tc.Touch(org)
	}
	close(release)
	tc.Flush()
	assert.Equal(t, 2, c.of(org))
}

// A failing or panicking run is logged; the Toucher keeps working.
func TestTouchFailures(t *testing.T) {
	c := newCounter()
	var n atomic.Int32
	tc := c.toucher(time.Hour, func(context.Context, uuid.UUID) error {
		if n.Add(1) == 1 {
			panic("bug")
		}
		return errors.New("db down")
	})
	org := uuid.Must(uuid.NewV4())
	tc.Touch(org)
	tc.Flush()
	tc.Touch(org)
	tc.Flush()
	tc.Touch(org)
	tc.Flush()
	assert.Equal(t, 3, c.of(org))
}

// At most `parallel` runs at a time.
func TestTouchBounded(t *testing.T) {
	var running, peak atomic.Int32
	tc := NewToucher(time.Hour, time.Second, 2, func(context.Context, uuid.UUID) error {
		cur := running.Add(1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return nil
	})
	for range 8 {
		tc.Touch(uuid.Must(uuid.NewV4()))
	}
	tc.Flush()
	assert.LessOrEqual(t, peak.Load(), int32(2))
	assert.Equal(t, int32(2), peak.Load())
}

// RunOrg raises and resolves only its organization's alerts: another organization's open alerts of the
// same keys are left as they are, even when the other organization's condition has cleared meanwhile.
func TestRunOrgLeavesOtherOrgs(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		now := time.Now()
		mine, other := newOrg(t, 0), newOrg(t, 0) // Free: 1 campaign
		campaign := func(org uuid.UUID) {
			exec(t, `INSERT INTO campaign (id, name, organization_id, status) VALUES ($1, 'C', $2, 'active')`, uuid.Must(uuid.NewV4()), org)
		}
		campaign(mine)
		campaign(other)
		rep, err := RunOnce(ctx, now)
		require.NoError(t, err)
		require.Equal(t, 2, rep.Raised)

		exec(t, `DELETE FROM campaign WHERE organization_id = $1`, other) // cleared, but only mine is checked
		rep, err = RunOrg(ctx, now, mine)
		require.NoError(t, err)
		assert.Equal(t, 0, rep.Resolved, "the other organization's alert stays open")
		assert.Equal(t, 1, rep.Open)

		exec(t, `DELETE FROM campaign WHERE organization_id = $1`, mine)
		rep, err = RunOrg(ctx, now, mine)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Resolved, "mine is resolved")

		rep, err = RunOnce(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Resolved, "the periodic run resolves the other one")

		_, err = RunOrg(ctx, now, uuid.Nil)
		assert.Error(t, err)
		_, err = notify.SyncOrgAlerts(ctx, now, mine, KeyUsageFull, []notify.Alert{{OrgID: other, Key: KeyUsageFull, Subject: "maxCampaigns",
			Severity: notify.SeverityProblem, Audience: notify.AudienceAdmins, Title: "x"}})
		assert.Error(t, err, "another organization's alert in a per-organization sync")
	})
}
