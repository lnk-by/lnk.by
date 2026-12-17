package blocked

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Runs the real 0028 backfill migration against a seeded blocked_attempt log and checks fraud_daily
// — validates the generated 31-column SQL and the day/attempt mapping.
func TestFraudDailyBackfillMigration(t *testing.T) {
	testdb.WithTables(t, []string{"fraud_daily", "blocked_attempt"}, func() {
		ctx := context.Background()
		now := time.Now().UTC()

		conn, err := db.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()

		// A flagged target seen 3 times, last today; a shortcode reservation that must be ignored.
		_, err = conn.Exec(ctx, "INSERT INTO blocked_attempt (id, kind, value, norm, attempts, updated_at) VALUES ($1,'target','http://x','x',3,$2)", service.UUID(), now)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "INSERT INTO blocked_attempt (id, kind, value, norm, attempts, updated_at) VALUES ($1,'shortcode','cnn','cnn',9,$2)", service.UUID(), now)
		require.NoError(t, err)

		sql, err := os.ReadFile("../../db/migrations/0028_fraud_daily_backfill.sql")
		require.NoError(t, err)
		_, err = conn.Exec(ctx, string(sql))
		require.NoError(t, err)

		var n int
		require.NoError(t, conn.QueryRow(ctx,
			fmt.Sprintf("SELECT d%02d FROM fraud_daily WHERE yr=$1 AND mon=$2", now.Day()),
			now.Year(), int(now.Month())).Scan(&n))
		assert.Equal(t, 3, n) // target counted, shortcode ignored
	})
}
