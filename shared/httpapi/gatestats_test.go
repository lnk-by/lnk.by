package httpapi

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lnk.by/shared/service/stats"
)

// TestGateStats: each stats level strips what the plan doesn't show; level 0 shows no counts, bots included.
func TestGateStats(t *testing.T) {
	full := func() *stats.Stats {
		return &stats.Stats{Total: 5, Bots: 2, ByDay: map[string]int{"d": 5}, ByHour: map[string]int{"h": 5},
			ByAgent: map[string]int{"device_bot": 2}, ByCountry: map[string]int{"IL": 5}}
	}
	st := full()
	gateStats(st, 0)
	assert.Zero(t, st.Total)
	assert.Zero(t, st.Bots)
	assert.Nil(t, st.ByDay)
	assert.Nil(t, st.ByAgent)

	st = full()
	gateStats(st, 1)
	assert.Equal(t, 5, st.Total)
	assert.Equal(t, 2, st.Bots)
	assert.Nil(t, st.ByDay)

	st = full()
	gateStats(st, 2)
	assert.NotNil(t, st.ByDay)
	assert.Nil(t, st.ByCountry)

	st = full()
	gateStats(st, 3)
	assert.Equal(t, map[string]int{"device_bot": 2}, st.ByAgent)
}
