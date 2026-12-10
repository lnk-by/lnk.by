package stats

import (
	"context"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRetrieveAndCSV(t *testing.T) {
	tables := []string{"total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		const key = "abc123"

		conn, err := db.Get(ctx)
		require.NoError(t, err)
		for _, tbl := range tables {
			_, err := conn.Exec(ctx, "INSERT INTO "+tbl+" (key) VALUES ($1)", key)
			require.NoError(t, err)
		}
		conn.Release()

		for i := 0; i < 2; i++ {
			require.NoError(t, Process(ctx, Event{Key: key, IP: "203.0.113.1", UserAgent: "Mozilla/5.0", Timestamp: time.Now().UTC()}))
		}

		s, err := Retrieve(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, 2, s.Total)
		assert.NotEmpty(t, s.ByDay)
		assert.NotEmpty(t, s.ByHour)
		assert.NotEmpty(t, s.ByCountry) // "UNKNOWN" without a GeoLite DB in tests

		out, err := CSV(s)
		require.NoError(t, err)
		assert.Contains(t, out, "dimension,bucket,count")
		assert.Contains(t, out, "total,,2")

		_, err = Retrieve(ctx, "no-such-key")
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}
