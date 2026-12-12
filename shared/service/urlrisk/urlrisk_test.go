package urlrisk

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func check(t *testing.T, raw string) Verdict {
	t.Helper()
	c := NewChecker(NoCache{}, Heuristic{})
	return c.Check(context.Background(), raw)
}

func TestHeuristicFlags(t *testing.T) {
	cyrA := "а"                                        // Cyrillic small 'а' (looks like Latin a)
	homograph := "https://p" + cyrA + "ypal.com/login" // paypal with a Cyrillic letter

	cases := []struct {
		raw  string
		want Risk
	}{
		{homograph, Suspicious},                     // mixed-script homograph
		{"https://g00gle.com", Suspicious},          // digit typosquat → skeleton "google"
		{"https://paypa1.com/account", Suspicious},  // 1→l typosquat
		{"http://paypal.com@evil.ru/x", Suspicious}, // credentials-in-URL obfuscation
		{"http://192.168.0.1/login", Suspicious},    // raw IP host
		{"https://www.google.com/search", Unknown},  // legit brand domain — not flagged
		{"https://example.com/some/path", Unknown},  // ordinary domain
		{"https://docs.google.com/d/abc", Unknown},  // legit subdomain of google.com
	}
	for _, c := range cases {
		assert.Equal(t, c.want, check(t, c.raw).Risk, "for %s", c.raw)
	}
}

// A customer-registered brand (e.g. Bank Hapoalim) is matched like a built-in: look-alikes
// are flagged, the real domain is not.
func TestHeuristicExtraBrands(t *testing.T) {
	h := Heuristic{Extra: func(context.Context) []Brand {
		return []Brand{{Name: "bankhapoalim.co.il", Skel: Skeleton("bankhapoalim"), Legit: map[string]bool{"bankhapoalim.co.il": true}}}
	}}
	c := NewChecker(NoCache{}, h)
	assert.Equal(t, Suspicious, c.Check(context.Background(), "https://bankhapoa1im.co.il/login").Risk) // 1→l typosquat
	assert.Equal(t, Suspicious, c.Check(context.Background(), "https://bank-hapoalim.co.il/x").Risk)    // hyphen
	assert.Equal(t, Unknown, c.Check(context.Background(), "https://bankhapoalim.co.il/login").Risk)    // the real one
}

func TestSkeleton(t *testing.T) {
	cyr := "pаypаl" // paypal written with Cyrillic a's
	assert.Equal(t, Skeleton("paypal"), Skeleton("paypa1"))
	assert.Equal(t, Skeleton("paypal"), Skeleton(cyr))
	assert.Equal(t, "google", Skeleton("g00gle"))
	assert.NotEqual(t, Skeleton("paypal"), Skeleton("amazon"))
}

// A fake reputation detector to exercise the checker's scope/shared-host/caching logic.
type fakeDetector struct {
	risk  Risk
	scope Scope
}

func (fakeDetector) Name() string { return "fake" }
func (d fakeDetector) Check(_ context.Context, _ *url.URL) (Verdict, error) {
	return Verdict{Risk: d.risk, Scope: d.scope, Detector: "fake", Reason: "test"}, nil
}

func TestSharedHostDemotesHostVerdictToURL(t *testing.T) {
	cache := NewMemCache(time.Minute, 100)
	c := NewChecker(cache, fakeDetector{risk: Malicious, scope: ScopeHost})

	// A host-scoped verdict on a shared host must be cached per-URL, not per-host, so a
	// different link on the same shared host is NOT condemned by the cache.
	v := c.Check(context.Background(), "https://bit.ly/badlink")
	require.Equal(t, Malicious, v.Risk)

	ctx := context.Background()
	_, hostCached := cache.Get(ctx, hostKey("bit.ly"))
	assert.False(t, hostCached, "shared host must not get a host-scoped cache entry")
	u, _ := normalize("https://bit.ly/badlink")
	_, urlCached := cache.Get(ctx, urlKey(u))
	assert.True(t, urlCached, "verdict should be cached per-URL for a shared host")
}

func TestHostVerdictCachedForNormalHost(t *testing.T) {
	cache := NewMemCache(time.Minute, 100)
	c := NewChecker(cache, fakeDetector{risk: Malicious, scope: ScopeHost})

	c.Check(context.Background(), "https://evil.example/a")
	// a different path on the same (non-shared) host is covered by the host-scoped cache
	v := c.Check(context.Background(), "https://evil.example/b")
	assert.Equal(t, Malicious, v.Risk)
	_, hostCached := cache.Get(context.Background(), hostKey("evil.example"))
	assert.True(t, hostCached)
}

func TestUnparseableIsSuspicious(t *testing.T) {
	assert.Equal(t, Suspicious, check(t, "not a url").Risk)
	assert.Equal(t, Suspicious, check(t, "javascript:alert(1)").Risk) // no host
}
