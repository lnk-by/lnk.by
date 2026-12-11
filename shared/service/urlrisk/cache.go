package urlrisk

import (
	"sync"
	"time"
)

// Cache stores combined verdicts by key (host- or url-scoped). Implementations must be
// safe for concurrent use. A shared/durable implementation (DB, DynamoDB) can replace the
// in-memory one for multi-instance deployments; see the redirect-cache design note.
type Cache interface {
	Get(key string) (Verdict, bool)
	Set(key string, v Verdict)
}

// NoCache disables caching (every Check runs the detectors).
type NoCache struct{}

func (NoCache) Get(string) (Verdict, bool) { return Verdict{}, false }
func (NoCache) Set(string, Verdict)        {}

// MemCache is a simple in-memory TTL cache with a soft size cap.
type MemCache struct {
	mu  sync.Mutex
	ttl time.Duration
	max int
	m   map[string]memEntry
}

type memEntry struct {
	v   Verdict
	exp time.Time
}

func NewMemCache(ttl time.Duration, max int) *MemCache {
	if max <= 0 {
		max = 10000
	}
	return &MemCache{ttl: ttl, max: max, m: make(map[string]memEntry)}
}

func (c *MemCache) Get(key string) (Verdict, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok {
		return Verdict{}, false
	}
	if time.Now().After(e.exp) {
		delete(c.m, key)
		return Verdict{}, false
	}
	return e.v, true
}

func (c *MemCache) Set(key string, v Verdict) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		c.evictExpired()
		if len(c.m) >= c.max {
			// still full — drop an arbitrary entry to stay bounded
			for k := range c.m {
				delete(c.m, k)
				break
			}
		}
	}
	c.m[key] = memEntry{v: v, exp: time.Now().Add(c.ttl)}
}

func (c *MemCache) evictExpired() {
	now := time.Now()
	for k, e := range c.m {
		if now.After(e.exp) {
			delete(c.m, k)
		}
	}
}
