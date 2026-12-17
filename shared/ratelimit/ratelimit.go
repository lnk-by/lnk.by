// Package ratelimit is a tiny in-memory fixed-window limiter for abuse-sensitive endpoints (login,
// password reset, signup). It is per-process — right for the single-box standalone server; a
// multi-instance hosted tier would front this with a shared store.
package ratelimit

import (
	"sync"
	"time"
)

// Limiter allows up to `limit` events per `window` per key.
type Limiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	buckets map[string]*bucket
}

type bucket struct {
	count   int
	resetAt time.Time
}

// New builds a limiter allowing `limit` events per `window`.
func New(limit int, window time.Duration) *Limiter {
	return &Limiter{limit: limit, window: window, buckets: map[string]*bucket{}}
}

// Allow records an attempt for key and reports whether it is within the limit, plus how long until
// the window resets when it is not.
func (l *Limiter) Allow(key string) (ok bool, retryAfter time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	// Opportunistic sweep so the map doesn't grow unbounded.
	if len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if now.After(b.resetAt) {
				delete(l.buckets, k)
			}
		}
	}

	b := l.buckets[key]
	if b == nil || now.After(b.resetAt) {
		l.buckets[key] = &bucket{count: 1, resetAt: now.Add(l.window)}
		return true, 0
	}
	b.count++
	if b.count > l.limit {
		return false, time.Until(b.resetAt)
	}
	return true, 0
}
