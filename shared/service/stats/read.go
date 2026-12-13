package stats

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Stats is the aggregated click statistics for one short URL, in a shape suited to
// charts (maps of bucket -> count) and CSV export.
type Stats struct {
	Key        string           `json:"key"`
	Total      int              `json:"total"`
	ByDay      map[string]int   `json:"byDay"`      // calendar date ("2026-10-15") -> clicks
	ByHour     map[string]int   `json:"byHour"`     // hour-of-day ("21"), summed over all days -> clicks
	ByHourDate map[string][]int `json:"byHourDate"` // calendar date -> [24] clicks per hour (UTC); powers range-scoped hourly charts
	ByAgent    map[string]int   `json:"byAgent"`    // user-agent bucket ("device_desktop") -> clicks
	ByCountry  map[string]int   `json:"byCountry"`  // ISO country / "UNKNOWN" -> clicks
}

// Retrieve returns the click statistics for a short-URL key. total/useragent/country are one
// row per key; daily/hourly are per-period rows (keyed by month / date), so byDay is a
// calendar-date series and byHour is the hour-of-day histogram summed across days. A key with
// no counters is ErrNotFound.
func Retrieve(ctx context.Context, key string) (*Stats, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	s := &Stats{Key: key}
	switch err := conn.QueryRow(ctx, "SELECT total FROM total_count WHERE key = $1", key).Scan(&s.Total); {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: no statistics for %q", service.ErrNotFound, key)
	case err != nil:
		return nil, fmt.Errorf("failed to read total count: %w", err)
	}

	if s.ByDay, err = dayStats(ctx, conn, key); err != nil {
		return nil, err
	}
	if s.ByHourDate, s.ByHour, err = hourStats(ctx, conn, key); err != nil {
		return nil, err
	}
	if s.ByAgent, err = wideRow(ctx, conn, "useragent_count", key, ""); err != nil {
		return nil, err
	}
	if s.ByCountry, err = wideRow(ctx, conn, "country_count", key, "c_"); err != nil {
		return nil, err
	}
	return s, nil
}

// hourStats reads the per-day hourly rows and returns both a date-keyed map (date -> [24]
// clicks-per-hour, UTC) and the all-time hour-of-day histogram ("00".."23" -> clicks) derived
// from it by summing across dates. The date-keyed map powers range-scoped hourly charts; the
// histogram is the lifetime "what time of day" view.
func hourStats(ctx context.Context, conn *pgxpool.Conn, key string) (byDate map[string][]int, byHour map[string]int, err error) {
	rows, err := conn.Query(ctx, "SELECT * FROM hourly_count WHERE key = $1", key)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query hourly_count: %w", err)
	}
	defer rows.Close()

	byDate = map[string][]int{}
	byHour = map[string]int{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read hourly_count row: %w", err)
		}
		var date string
		hours := make([]int, 24)
		nonZero := false
		for i, fd := range rows.FieldDescriptions() {
			switch name := string(fd.Name); {
			case name == "bucket_date":
				date = asDate(vals[i])
			case strings.HasPrefix(name, "hour"):
				if h, convErr := strconv.Atoi(strings.TrimPrefix(name, "hour")); convErr == nil && h >= 0 && h < 24 {
					if n := asInt(vals[i]); n != 0 {
						hours[h] = n
						byHour[fmt.Sprintf("%02d", h)] += n
						nonZero = true
					}
				}
			}
		}
		if date != "" && nonZero {
			byDate[date] = hours
		}
	}
	return byDate, byHour, rows.Err()
}

// dayStats expands the per-month daily rows into a calendar-date series ("YYYY-MM-DD" -> clicks).
func dayStats(ctx context.Context, conn *pgxpool.Conn, key string) (map[string]int, error) {
	rows, err := conn.Query(ctx, "SELECT * FROM daily_count WHERE key = $1", key)
	if err != nil {
		return nil, fmt.Errorf("failed to query daily_count: %w", err)
	}
	defer rows.Close()

	out := map[string]int{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, fmt.Errorf("failed to read daily_count row: %w", err)
		}
		var yr, mon int
		days := map[int]int{} // day-of-month -> clicks, for this row
		for i, fd := range rows.FieldDescriptions() {
			switch name := string(fd.Name); {
			case name == "yr":
				yr = asInt(vals[i])
			case name == "mon":
				mon = asInt(vals[i])
			case strings.HasPrefix(name, "d"):
				if dom, convErr := strconv.Atoi(strings.TrimPrefix(name, "d")); convErr == nil {
					if n := asInt(vals[i]); n != 0 {
						days[dom] = n
					}
				}
			}
		}
		for dom, n := range days {
			out[fmt.Sprintf("%04d-%02d-%02d", yr, mon, dom)] = n
		}
	}
	return out, rows.Err()
}

// wideRow reads the single counter row for key from one of the wide stats tables and
// returns the non-zero columns as a map, stripping the given column-name prefix. table is
// an internal constant, never user input.
func wideRow(ctx context.Context, conn *pgxpool.Conn, table, key, prefix string) (map[string]int, error) {
	rows, err := conn.Query(ctx, "SELECT * FROM "+table+" WHERE key = $1", key)
	if err != nil {
		return nil, fmt.Errorf("failed to query %s: %w", table, err)
	}
	defer rows.Close()

	out := map[string]int{}
	if !rows.Next() {
		return out, rows.Err()
	}
	vals, err := rows.Values()
	if err != nil {
		return nil, fmt.Errorf("failed to read %s row: %w", table, err)
	}
	for i, fd := range rows.FieldDescriptions() {
		name := string(fd.Name)
		if name == "key" {
			continue
		}
		if n := asInt(vals[i]); n != 0 {
			out[strings.TrimPrefix(name, prefix)] = n
		}
	}
	return out, rows.Err()
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	default:
		return 0
	}
}

// asDate formats a DATE column value (pgx decodes it to time.Time) as "YYYY-MM-DD".
func asDate(v any) string {
	if t, ok := v.(time.Time); ok {
		return t.Format("2006-01-02")
	}
	return ""
}

// CSV renders the stats as a tidy long-format table (dimension,bucket,count), suitable
// for download and analysis.
func CSV(s *Stats) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"dimension", "bucket", "count"})
	_ = w.Write([]string{"total", "", strconv.Itoa(s.Total)})
	writeDim(w, "day", s.ByDay)
	writeDim(w, "hour", s.ByHour)
	writeHourDate(w, s.ByHourDate)
	writeDim(w, "useragent", s.ByAgent)
	writeDim(w, "country", s.ByCountry)
	w.Flush()
	return b.String(), w.Error()
}

// writeHourDate emits the date-resolved hourly counts as "hourdate","YYYY-MM-DD HH",count rows.
func writeHourDate(w *csv.Writer, m map[string][]int) {
	dates := make([]string, 0, len(m))
	for d := range m {
		dates = append(dates, d)
	}
	sort.Strings(dates)
	for _, d := range dates {
		for h, n := range m[d] {
			if n != 0 {
				_ = w.Write([]string{"hourdate", fmt.Sprintf("%s %02d", d, h), strconv.Itoa(n)})
			}
		}
	}
}

func writeDim(w *csv.Writer, dim string, m map[string]int) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_ = w.Write([]string{dim, k, strconv.Itoa(m[k])})
	}
}
