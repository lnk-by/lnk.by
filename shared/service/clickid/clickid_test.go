package clickid

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNewEmbedsTheSecond(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 11, 12, 500, time.UTC)
	id := New(now)
	assert.Positive(t, id)
	assert.Equal(t, now.Truncate(time.Second), Time(id))
	assert.NotEqual(t, id, New(now), "the random half differs")
}

func TestNewBeforeEpochClampsToZeroSeconds(t *testing.T) {
	id := New(Epoch.Add(-time.Hour))
	assert.Equal(t, Epoch, Time(id))
}

func TestFormatParseRoundTrip(t *testing.T) {
	for _, id := range []int64{1, 61, 62, 1 << 32, New(time.Now()), 1<<63 - 1} {
		s := Format(id)
		assert.LessOrEqual(t, len(s), MaxLen)
		got, ok := Parse(s)
		assert.True(t, ok, s)
		assert.Equal(t, id, got)
	}
}

func TestParseRejects(t *testing.T) {
	for _, s := range []string{"", "0", "000", "abc-def", "a b", "zzzzzzzzzzzz", "AzL8n0Y58m8", "é"} {
		_, ok := Parse(s)
		assert.False(t, ok, s)
	}
	assert.Equal(t, "", Format(0))
	assert.Equal(t, "", Format(-5))
}
