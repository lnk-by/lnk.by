package urlrisk

import (
	"context"
	"os"
	"testing"
	"time"

	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := testdb.Start(context.Background())
			defer stop()
			return m.Run()
		}(),
	)
}

func TestDBCacheRoundTrip(t *testing.T) {
	ctx := context.Background()
	c := NewDBCache(time.Hour)

	_, ok := c.Get(ctx, "u:dbcache.test/x")
	assert.False(t, ok, "miss before set")

	c.Set(ctx, "u:dbcache.test/x", Verdict{Risk: Malicious, Scope: ScopeURL, Detector: "t", Reason: "bad"})
	v, ok := c.Get(ctx, "u:dbcache.test/x")
	require.True(t, ok)
	assert.Equal(t, Malicious, v.Risk)
	assert.Equal(t, ScopeURL, v.Scope)
	assert.Equal(t, "bad", v.Reason)

	// upsert overwrites
	c.Set(ctx, "u:dbcache.test/x", Verdict{Risk: Safe, Scope: ScopeURL})
	v, _ = c.Get(ctx, "u:dbcache.test/x")
	assert.Equal(t, Safe, v.Risk)
}

func TestDBCacheExpiry(t *testing.T) {
	ctx := context.Background()
	c := NewDBCache(-time.Hour) // writes an already-expired row
	c.Set(ctx, "u:dbcache.expired/x", Verdict{Risk: Malicious})
	_, ok := c.Get(ctx, "u:dbcache.expired/x")
	assert.False(t, ok, "expired entry must be a miss")
}
