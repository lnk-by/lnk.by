package urlrisk

import (
	"context"
	"sync"
	"time"
)

// Cache stores combined verdicts by key (host- or url-scoped). Implementations must be safe
// for concurrent use and should fail soft (a cache error is a miss, never an error to the
// caller). ctx is threaded through for DB-backed implementations.
type Cache interface {
	Get(ctx context.Context, key string) (Verdict, bool)
	Set(ctx context.Context, key string, v Verdict)
}

// NoCache disables caching (every Check runs the detectors).
type NoCache struct{}

func (NoCache) Get(context.Context, string) (Verdict, bool) { return Verdict{}, false }
func (NoCache) Set(context.Context, string, Verdict)        {}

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

func (c *MemCache) Get(_ context.Context, key string) (Verdict, bool) {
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

func (c *MemCache) Set(_ context.Context, key string, v Verdict) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		c.evictExpired()
		if len(c.m) >= c.max {
			for k := range c.m { // still full — drop an arbitrary entry to stay bounded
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

// Tiered checks l1 (fast, e.g. in-memory) then l2 (persistent, e.g. DB), populating l1 on an
// l2 hit and writing both on Set. Use it to keep expensive external verdicts across restarts
// and instances while serving most reads from memory.
type Tiered struct {
	l1, l2 Cache
}

func NewTiered(l1, l2 Cache) *Tiered { return &Tiered{l1: l1, l2: l2} }

func (t *Tiered) Get(ctx context.Context, key string) (Verdict, bool) {
	if v, ok := t.l1.Get(ctx, key); ok {
		return v, true
	}
	if v, ok := t.l2.Get(ctx, key); ok {
		t.l1.Set(ctx, key, v)
		return v, true
	}
	return Verdict{}, false
}

func (t *Tiered) Set(ctx context.Context, key string, v Verdict) {
	t.l1.Set(ctx, key, v)
	t.l2.Set(ctx, key, v)
}
