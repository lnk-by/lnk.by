package linkhealth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://Shop.Example.com/a?b#c":    "shop.example.com",
		"http://user:pw@example.com:8080/x": "example.com",
		"HTTPS://EXAMPLE.COM.":              "example.com",
		"https://xn--80ak6aa92e.com/":       "xn--80ak6aa92e.com",
		"ftp://example.com/":                "",
		"example.com/path":                  "",
		"https://[2001:db8::1]/":            "",
		"":                                  "",
		"https://www.example.com":           "www.example.com",
		"  https://padded.example.org/x  ":  "padded.example.org",
	}
	for in, want := range cases {
		assert.Equal(t, want, HostOf(in), in)
	}
	assert.Equal(t, "", NormalizeHost("a/b"))
	assert.Equal(t, "example.com", NormalizeHost(" Example.COM. "))
	assert.Equal(t, "https://h.test/", rootURL("HTTPS://user@H.test/a?b"))
	assert.Equal(t, "http://h.test:8080/", rootURL("http://h.test:8080/x"))
	assert.Equal(t, "", rootURL("not a url"))
}

func TestAdvance(t *testing.T) {
	th := Thresholds{Fail: 3, Recover: 2, Retry: time.Minute}
	ok := Result{Status: 200}
	bad := Result{Status: 503, Cause: CauseFailing}
	wall := Result{Status: 403, Cause: CauseUnverifiable}

	// unknown → up at the first success
	c, changed, confirming := advance(counters{State: StateUnknown}, ok, th)
	assert.Equal(t, StateUp, c.State)
	assert.True(t, changed)
	assert.False(t, confirming)

	// up → down after 3 failures, confirming in between
	for i := 1; i <= 2; i++ {
		c, changed, confirming = advance(c, bad, th)
		assert.Equal(t, StateUp, c.State)
		assert.False(t, changed)
		assert.True(t, confirming)
		assert.Equal(t, i, c.Fails)
	}
	c, changed, _ = advance(c, bad, th)
	assert.Equal(t, StateDown, c.State)
	assert.Equal(t, CauseFailing, c.Cause)
	assert.True(t, changed)

	// still down: the latest cause, no change
	c, changed, confirming = advance(c, Result{Cause: CauseUnreachable}, th)
	assert.Equal(t, CauseUnreachable, c.Cause)
	assert.False(t, changed)
	assert.False(t, confirming)

	// back up after 2 successes
	c, changed, confirming = advance(c, ok, th)
	assert.Equal(t, StateDown, c.State)
	assert.True(t, confirming)
	assert.False(t, changed)
	c, changed, _ = advance(c, ok, th)
	assert.Equal(t, StateUp, c.State)
	assert.Equal(t, CauseNone, c.Cause)
	assert.True(t, changed)

	// a success in the middle resets the failures
	c, _, _ = advance(c, bad, th)
	c, _, _ = advance(c, ok, th)
	assert.Equal(t, 0, c.Fails)

	// 401/403/429 → unverifiable, never down
	for range 3 {
		c, changed, _ = advance(c, wall, th)
	}
	assert.Equal(t, StateUnverifiable, c.State)
	assert.True(t, changed)
}

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	c, err := configFrom(get)
	require.NoError(t, err)
	assert.Equal(t, DefaultConfig(), c)

	env = map[string]string{"HEALTH_CHECKS": "off", "HEALTH_TICK": "5s", "HEALTH_BATCH": "10", "HEALTH_CONCURRENCY": "4",
		"HEALTH_HOST_SPACING": "0s", "HEALTH_TIMEOUT": "3s", "HEALTH_FAIL_THRESHOLD": "2", "HEALTH_RECOVER_THRESHOLD": "1",
		"HEALTH_RETRY_SECONDS": "5", "HEALTH_RECONCILE_INTERVAL": "1m"}
	c, err = configFrom(get)
	require.NoError(t, err)
	assert.False(t, c.Enabled)
	assert.Equal(t, 5*time.Second, c.Tick)
	assert.Equal(t, 10, c.Batch)
	assert.Equal(t, 4, c.Concurrency)
	assert.Zero(t, c.HostSpacing)
	assert.Equal(t, 3*time.Second, c.Timeout)
	assert.Equal(t, Thresholds{Fail: 2, Recover: 1, Retry: 5 * time.Second}, c.Thresholds)
	assert.Equal(t, time.Minute, c.ReconcileInterval)

	for k, v := range map[string]string{"HEALTH_CHECKS": "maybe", "HEALTH_TICK": "1ms", "HEALTH_BATCH": "0", "HEALTH_RETRY_SECONDS": "x", "HEALTH_TIMEOUT": "soon"} {
		env = map[string]string{k: v}
		_, err = configFrom(get)
		assert.Error(t, err, k)
	}
}
