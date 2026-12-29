package stats

import (
	"context"
	"fmt"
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

		now := time.Now().UTC()
		for i := 0; i < 2; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, IP: "203.0.113.1", UserAgent: "Mozilla/5.0", Timestamp: now}))
		}

		s, err := Retrieve(ctx, key, time.Time{})
		require.NoError(t, err)
		assert.Equal(t, 7, s.Total) // 5 archived humans + 2; bots (archived and the old one) never count
		assert.Equal(t, 1, s.ByDay[old.Format("2006-01-02")])
		assert.Equal(t, 1, s.ByAgent["device_bot"])
		assert.Equal(t, 3, s.ByAgent["os_other"])

		// from a history limit on: the series drop the old click, the lifetime total keeps it
		s, err = Retrieve(ctx, key, time.Now().UTC().AddDate(0, 0, -30))
		require.NoError(t, err)
		assert.Equal(t, 7, s.Total)
		assert.Len(t, s.ByDay, 1)
		assert.Zero(t, s.ByAgent["device_bot"])
		assert.Equal(t, 2, s.ByDay[now.Format("2006-01-02")])                  // calendar-date series
		assert.Equal(t, 2, s.ByHour[fmt.Sprintf("%02d", now.Hour())])          // hour-of-day histogram
		assert.Equal(t, 2, s.ByHourDate[now.Format("2006-01-02")][now.Hour()]) // date-resolved hourly
		assert.NotEmpty(t, s.ByCountry)                                        // "UNKNOWN" without a GeoLite DB in tests

		out, err := CSV(s)
		require.NoError(t, err)
		assert.Contains(t, out, "dimension,bucket,count")
		assert.Contains(t, out, "total,,7")
		assert.Contains(t, out, fmt.Sprintf("hourdate,%s %02d,2", now.Format("2006-01-02"), now.Hour())) // date-resolved hourly in CSV

		_, err = Retrieve(ctx, "no-such-key", time.Time{})
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}
