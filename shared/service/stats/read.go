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
	ByAgent    map[string]int   `json:"byAgent"`    // device_*, os_*, browser_* ("device_desktop"; device_bot for bots) -> clicks
	ByCountry  map[string]int   `json:"byCountry"`  // ISO country / "UNKNOWN" -> clicks
}

// Retrieve returns the lifetime click statistics of a short-URL key from click_event. Total counts human
// clicks only, as Totals, the click limits (LimitUsages) and Analytics do; the series and breakdowns count
// every click, bots in the device_bot bucket. Days and hours are UTC; byHour is the hour-of-day histogram
// summed across days. Total is lifetime: it adds the human clicks of months already dropped
// (archived_clicks - archived_bot_clicks). The series and breakdowns count clicks from since on (the plan's history; zero = all
// that are kept); Total counts the earlier ones too. A key that isn't a link is ErrNotFound.
func Retrieve(ctx context.Context, key string, since time.Time) (*Stats, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	s := &Stats{Key: key, ByDay: map[string]int{}, ByHour: map[string]int{}, ByHourDate: map[string][]int{},
		ByAgent: map[string]int{}, ByCountry: map[string]int{}}
	var archived int64
	switch err := conn.QueryRow(ctx, "SELECT archived_clicks - archived_bot_clicks FROM shorturl WHERE key = $1", key).Scan(&archived); {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("%w: no statistics for %q", service.ErrNotFound, key)
	case err != nil:
		return nil, fmt.Errorf("failed to read the link: %w", err)
	}
	s.Total = int(archived)

	// one pass over the link's clicks: the (UTC hour, country, device, OS, browser, bot) cells, summed in
	// Go; clicks before since only count in Total (hour NULL), bots never do
	rows, err := conn.Query(ctx, `SELECT CASE WHEN ts >= $2 THEN date_trunc('hour', ts AT TIME ZONE 'UTC') END AS h,
		CASE WHEN ts >= $2 THEN country END, CASE WHEN ts >= $2 THEN CASE WHEN bot THEN 'bot' ELSE device END END,
		CASE WHEN ts >= $2 THEN os END, CASE WHEN ts >= $2 THEN browser END, bot, count(*)::int
		FROM click_event WHERE key = $1 GROUP BY 1, 2, 3, 4, 5, 6`, key, since)
	if err != nil {
		return nil, fmt.Errorf("failed to query clicks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var at *time.Time
		var country, device, os, browser *string
		var bot bool
		var n int
		if err := rows.Scan(&at, &country, &device, &os, &browser, &bot, &n); err != nil {
			return nil, fmt.Errorf("failed to read clicks: %w", err)
		}
		if !bot {
			s.Total += n
		}
		if at == nil {
			continue // before since
		}
		date, hour := at.Format(time.DateOnly), at.Hour()
		s.ByDay[date] += n
		s.ByHour[fmt.Sprintf("%02d", hour)] += n
		if s.ByHourDate[date] == nil {
			s.ByHourDate[date] = make([]int, 24)
		}
		s.ByHourDate[date][hour] += n
		s.ByAgent["device_"+*device] += n
		s.ByAgent["os_"+*os] += n
		s.ByAgent["browser_"+*browser] += n
		s.ByCountry[*country] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s, nil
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
