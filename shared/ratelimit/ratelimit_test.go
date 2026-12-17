package ratelimit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLimiter(t *testing.T) {
	l := New(3, time.Hour)
	for i := 0; i < 3; i++ {
		ok, _ := l.Allow("a")
		assert.True(t, ok, "attempt %d should pass", i+1)
	}
	ok, retry := l.Allow("a")
	assert.False(t, ok)
	assert.Greater(t, retry, time.Duration(0))

	// A different key is independent.
	ok, _ = l.Allow("b")
	assert.True(t, ok)
}

func TestLimiterWindowReset(t *testing.T) {
	l := New(1, time.Millisecond)
	ok, _ := l.Allow("k")
	assert.True(t, ok)
	ok, _ = l.Allow("k")
	assert.False(t, ok)
	time.Sleep(2 * time.Millisecond)
	ok, _ = l.Allow("k") // window elapsed → allowed again
	assert.True(t, ok)
}
