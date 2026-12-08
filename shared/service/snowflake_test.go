package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A Snowflake ID is a positive int64, so its base-62 encoding is 10 or 11
// characters: the value grows monotonically with time and is capped at 11
// digits by math.MaxInt64. Asserting an exact length is time-fragile (it used
// to be 10 and became 11 as the epoch offset grew), so we assert the range.
func assertKeyLen(t *testing.T, id string) {
	t.Helper()
	assert.GreaterOrEqual(t, len(id), 10)
	assert.LessOrEqual(t, len(id), 11)
}

func TestGenerateId(t *testing.T) {
	generator, err := NewDefaultGenerator()
	assert.NoError(t, err)

	id1 := EncodeBase62(generator.NextID())
	assertKeyLen(t, id1)

	id2 := EncodeBase62(generator.NextID())
	assertKeyLen(t, id2)

	assert.NotEqual(t, id1, id2)
}

func TestGenerateBase62Id(t *testing.T) {
	generator, err := NewDefaultGenerator()
	assert.NoError(t, err)

	id1 := generator.NextBase62ID()
	assertKeyLen(t, id1)

	id2 := generator.NextBase62ID()
	assertKeyLen(t, id2)

	assert.NotEqual(t, id1, id2)
}
