package stats

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/stats/maxmind"
)

type Event struct {
	Key       string    `json:"key"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Referer   string    `json:"referer,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Language  string    `json:"language,omitempty"`
}

// The daily/hourly tables carry the period in their key, so these receivers UPSERT the row
// for the current period (it may not exist yet) and bump the single column for this
// day-of-month / this hour. Everything is UTC so the increment and the redirect's limit check
// always address the same bucket. total/useragent/country are one row per key (seeded on
// create), so they stay plain UPDATEs.
var receivers []func(context.Context, Event) string = []func(context.Context, Event) string{
	func(ctx context.Context, e Event) string {
		return "UPDATE total_count SET total = total + 1 WHERE key = $1"
	},
	func(ctx context.Context, e Event) string {
		t := e.Timestamp.UTC()
		col := fmt.Sprintf("d%02d", t.Day())
		return fmt.Sprintf(
			"INSERT INTO daily_count (key, yr, mon, %[1]s) VALUES ($1, %[2]d, %[3]d, 1) "+
				"ON CONFLICT (key, yr, mon) DO UPDATE SET %[1]s = daily_count.%[1]s + 1",
			col, t.Year(), int(t.Month()))
	},
	func(ctx context.Context, e Event) string {
		t := e.Timestamp.UTC()
		col := fmt.Sprintf("hour%02d", t.Hour())
		return fmt.Sprintf(
			"INSERT INTO hourly_count (key, bucket_date, %[1]s) VALUES ($1, '%[2]s', 1) "+
				"ON CONFLICT (key, bucket_date) DO UPDATE SET %[1]s = hourly_count.%[1]s + 1",
			col, t.Format("2006-01-02"))
	},
	updateUserAgentBasedStatistics,
	geoFactory(maxmind.IPToCountry),
}

func Process(ctx context.Context, event Event) error {
	slog.Info("Processing stats", "key", event.Key, "ts", event.Timestamp)
	return db.BulkUpdateWithID(ctx, receivers, event, event.Key)
}

func (e *Event) FieldsPtrs() []any {
	return []any{&e.Key}
}

func (e *Event) FieldsVals() []any {
	return []any{e.Key}
}

func (e *Event) Validate() error {
	if e.Key == "" {
		return errors.New("key is required")
	}

	return nil
}

func (u *Event) Generate() {
}

// Seed SQLs for the one-row-per-key counter tables. daily_count/hourly_count are NOT seeded —
// their rows are created lazily per period by the UPSERT receivers above.
var (
	CreateTotalSQL     service.CreateSQL[*Event] = "INSERT INTO total_count (key) VALUES ($1)"
	CreateUserAgentSQL service.CreateSQL[*Event] = "INSERT INTO useragent_count (key) VALUES ($1)"
	CreateCountrySQL   service.CreateSQL[*Event] = "INSERT INTO country_count (key) VALUES ($1)"
)
