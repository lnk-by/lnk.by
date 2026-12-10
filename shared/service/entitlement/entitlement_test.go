package entitlement

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFor(t *testing.T) {
	// free tier (0): bounded, no custom keys
	free := For(0)
	assert.Equal(t, 0, free.Plan)
	assert.False(t, free.CustomKeys)
	assert.Equal(t, 25, free.MaxShortURLs)

	// a paid tier unlocks custom keys
	assert.True(t, For(1).CustomKeys)

	// the top tier is unlimited
	top := For(len(ladder) - 1)
	assert.True(t, Unlimited(top.MaxShortURLs))

	// a plan above the ladder clamps to the top tier but echoes the requested level
	high := For(99)
	assert.Equal(t, 99, high.Plan)
	assert.True(t, high.CustomKeys)
	assert.True(t, Unlimited(high.MaxShortURLs))

	// a negative plan clamps to free
	neg := For(-5)
	assert.Equal(t, -5, neg.Plan)
	assert.False(t, neg.CustomKeys)
	assert.Equal(t, 25, neg.MaxShortURLs)
}

func TestUnlimited(t *testing.T) {
	assert.True(t, Unlimited(-1))
	assert.False(t, Unlimited(0))
	assert.False(t, Unlimited(25))
}
