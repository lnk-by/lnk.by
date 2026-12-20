package stats

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetrieveAndCSV(t *testing.T) {
	tables := []string{"total_count", "daily_count", "hourly_count", "useragent_count", "country_count", "click_dim_daily", "click_dim_hourly", "bot_hourly_count"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		const key = "abc123"

		// seed only the one-row-per-key counters; daily/hourly are created by Process's upserts
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		for _, tbl := range []string{"total_count", "useragent_count", "country_count"} {
			_, err := conn.Exec(ctx, "INSERT INTO "+tbl+" (key) VALUES ($1)", key)
			require.NoError(t, err)
		}
		conn.Release()

		now := time.Now().UTC()
		for i := 0; i < 2; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, IP: "203.0.113.1", UserAgent: "Mozilla/5.0", Timestamp: now}))
		}

		s, err := Retrieve(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, 2, s.Total)
		assert.Equal(t, 2, s.ByDay[now.Format("2006-01-02")])                  // calendar-date series
		assert.Equal(t, 2, s.ByHour[fmt.Sprintf("%02d", now.Hour())])          // hour-of-day histogram
		assert.Equal(t, 2, s.ByHourDate[now.Format("2006-01-02")][now.Hour()]) // date-resolved hourly
		assert.NotEmpty(t, s.ByCountry)                                        // "UNKNOWN" without a GeoLite DB in tests

		out, err := CSV(s)
		require.NoError(t, err)
		assert.Contains(t, out, "dimension,bucket,count")
		assert.Contains(t, out, "total,,2")
		assert.Contains(t, out, fmt.Sprintf("hourdate,%s %02d,2", now.Format("2006-01-02"), now.Hour())) // date-resolved hourly in CSV

		_, err = Retrieve(ctx, "no-such-key")
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}
