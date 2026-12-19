package stats

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurge(t *testing.T) {
	tables := append([]string{"shorturl", "organization"}, countTables...)
	testdb.WithTables(t, tables, func() {
		free, unlimited, blocked := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
		exec(t, `INSERT INTO organization (id, name, plan, status) VALUES
			($1, 'Free', 0, 'active'), ($2, 'Enterprise', 3, 'active'), ($3, 'Blocked', 0, 'blocked')`, free, unlimited, blocked)
		exec(t, `INSERT INTO shorturl (key, target, organization_id) VALUES
			('f', 'https://e.x', $1), ('u', 'https://e.x', $2), ('b', 'https://e.x', $3)`, free, unlimited, blocked)

		now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
		// the free plan keeps 30 days + 30 days grace: anything before 2026-04-16 goes
		old, recent := "2026-04-10", "2026-04-20"
		for _, k := range []string{"f", "u", "b"} {
			for _, d := range []string{old, recent} {
				exec(t, "INSERT INTO hourly_count (key, bucket_date, hour01) VALUES ($1, $2, 1)", k, d)
				exec(t, "INSERT INTO bot_hourly_count (key, bucket_date, hour01) VALUES ($1, $2, 1)", k, d)
				exec(t, "INSERT INTO click_dim_daily (key, day, dim, value, clicks) VALUES ($1, $2, 'referrer', 'x.com', 1)", k, d)
				exec(t, "INSERT INTO click_dim_hourly (key, at, dim, value, clicks) VALUES ($1, $2::date + interval '5 hours', 'source', 'qr', 1)", k, d)
			}
			// March ended before the cutoff; April did not
			exec(t, "INSERT INTO daily_count (key, yr, mon, d01) VALUES ($1, 2026, 3, 1), ($1, 2026, 4, 1)", k)
			exec(t, "INSERT INTO total_count (key, total) VALUES ($1, 9)", k)
		}

		n, err := Purge(context.Background(), now)
		require.NoError(t, err)
		assert.Equal(t, int64(5), n) // f: one hourly, one bot hourly, one daily and one hourly breakdown, one month

		count := func(sql, key string) int { return testdb.ScanInt(t, sql, key) }
		assert.Equal(t, 1, count("SELECT count(*) FROM hourly_count WHERE key = $1", "f"))
		assert.Equal(t, 1, count("SELECT count(*) FROM click_dim_hourly WHERE key = $1", "f"))
		assert.Equal(t, 1, count("SELECT count(*) FROM bot_hourly_count WHERE key = $1", "f"))
		assert.Equal(t, 1, count("SELECT count(*) FROM click_dim_daily WHERE key = $1", "f"))
		assert.Equal(t, 4, count("SELECT mon FROM daily_count WHERE key = $1", "f"))
		assert.Equal(t, 9, count("SELECT total FROM total_count WHERE key = $1", "f"), "lifetime totals are kept")
		// the unlimited plan keeps everything
		assert.Equal(t, 2, count("SELECT count(*) FROM hourly_count WHERE key = $1", "u"))
		assert.Equal(t, 2, count("SELECT count(*) FROM daily_count WHERE key = $1", "u"))
		// a blocked org keeps its stats (and doesn't stop the purge of the others)
		assert.Equal(t, 2, count("SELECT count(*) FROM hourly_count WHERE key = $1", "b"))
	})
}
