package stats

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetrieveAndCSV(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "click_event"}, func() {
		ctx := context.Background()
		const key = "abc123"
		// 7 archived clicks, 2 of them bots
		exec(t, "INSERT INTO shorturl (key, target, archived_clicks, archived_bot_clicks) VALUES ($1, 'https://example.com', 7, 2)", key)
		old := time.Now().UTC().AddDate(0, 0, -40)
		require.NoError(t, Process(ctx, Event{Key: key, UserAgent: botUA, Timestamp: old}))
		require.NoError(t, Process(ctx, Event{Key: key, IP: "203.0.113.1", UserAgent: "Mozilla/5.0", Timestamp: old}))

		now := time.Now().UTC()
		for i := 0; i < 2; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, IP: "203.0.113.1", UserAgent: "Mozilla/5.0", Timestamp: now}))
		}
		require.NoError(t, Process(ctx, Event{Key: key, UserAgent: botUA, Timestamp: now}))

		sum := func(m map[string]int, prefix string) int {
			n := 0
			for k, v := range m {
				if strings.HasPrefix(k, prefix) {
					n += v
				}
			}
			return n
		}
		const archivedHumans = 5

		s, err := Retrieve(ctx, key, time.Time{})
		require.NoError(t, err)
		assert.Equal(t, 8, s.Total) // 5 archived humans + 3 kept; bots (archived and kept) never count
		assert.Equal(t, 4, s.Bots)  // 2 archived + 2 kept, counted apart
		assert.Equal(t, 1, s.ByDay[old.Format(time.DateOnly)], "the old bot is not in the series")
		assert.Equal(t, 2, s.ByDay[now.Format(time.DateOnly)], "today's bot is not in the series")
		assert.Equal(t, s.Total-archivedHumans, sum(s.ByDay, ""), "the series sum to the total of the clicks they cover")
		assert.Equal(t, 3, sum(s.ByHour, ""))
		assert.Equal(t, 3, sum(s.ByCountry, ""))
		assert.Equal(t, 3, sum(s.ByAgent, "os_"))
		assert.Equal(t, 3, sum(s.ByAgent, "browser_"))
		assert.Equal(t, 2, s.ByAgent["device_bot"]) // the only place bots show in the breakdowns
		assert.Equal(t, 5, sum(s.ByAgent, "device_"))

		// from a history limit on: the series drop the old clicks, the lifetime total and bots keep them
		s, err = Retrieve(ctx, key, time.Now().UTC().AddDate(0, 0, -30))
		require.NoError(t, err)
		assert.Equal(t, 8, s.Total)
		assert.Equal(t, 4, s.Bots)
		assert.Len(t, s.ByDay, 1)
		assert.Equal(t, 1, s.ByAgent["device_bot"])
		assert.Equal(t, 2, s.ByDay[now.Format(time.DateOnly)])                  // calendar-date series
		assert.Equal(t, 2, s.ByHour[fmt.Sprintf("%02d", now.Hour())])           // hour-of-day histogram
		assert.Equal(t, 2, s.ByHourDate[now.Format(time.DateOnly)][now.Hour()]) // date-resolved hourly
		assert.Equal(t, 2, sum(s.ByCountry, ""))                                // "UNKNOWN" without a GeoLite DB in tests
		assert.Equal(t, 2, sum(s.ByAgent, "os_"))
		assert.Equal(t, 2, sum(s.ByAgent, "browser_"))

		out, err := CSV(s)
		require.NoError(t, err)
		assert.Contains(t, out, "dimension,bucket,count")
		assert.Contains(t, out, "total,,8")
		assert.Contains(t, out, "bots,,4")
		assert.Contains(t, out, "useragent,device_bot,1")
		assert.Contains(t, out, fmt.Sprintf("hourdate,%s %02d,2", now.Format(time.DateOnly), now.Hour())) // date-resolved hourly in CSV

		_, err = Retrieve(ctx, "no-such-key", time.Time{})
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}
