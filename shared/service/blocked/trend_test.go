package blocked

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := db.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// RecordDaily buckets by UTC day, and Trend returns the window oldest-first, zero-filled, ending
// today.
func TestTrend(t *testing.T) {
	db.WithTables(t, []string{"fraud_daily"}, func() {
		ctx := context.Background()
		now := time.Now().UTC()

		require.NoError(t, RecordDaily(ctx, now))
		require.NoError(t, RecordDaily(ctx, now))
		require.NoError(t, RecordDaily(ctx, now.AddDate(0, 0, -1)))

		series, err := Trend(ctx, 7)
		require.NoError(t, err)
		require.Len(t, series, 7)

		assert.Equal(t, now.Format("2006-01-02"), series[6].Date) // last = today
		assert.Equal(t, 2, series[6].Count)                       // two attempts today
		assert.Equal(t, 1, series[5].Count)                       // one yesterday
		assert.Equal(t, 0, series[0].Count)                       // nothing 6 days ago
	})
}
