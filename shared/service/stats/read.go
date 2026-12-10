package stats

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Stats is the aggregated click statistics for one short URL, in a shape suited to
// charts (maps of bucket -> count) and CSV export.
type Stats struct {
	Key       string         `json:"key"`
	Total     int            `json:"total"`
	ByDay     map[string]int `json:"byDay"`     // day-of-year ("343") -> clicks
	ByHour    map[string]int `json:"byHour"`    // hour-of-day ("21") -> clicks
	ByAgent   map[string]int `json:"byAgent"`   // user-agent bucket ("device_desktop") -> clicks
	ByCountry map[string]int `json:"byCountry"` // ISO country / "UNKNOWN" -> clicks
}

// Retrieve returns the click statistics for a short-URL key, reading the counter tables
// seeded and incremented by the redirect path. A key with no counters is ErrNotFound.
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

	if s.ByDay, err = wideRow(ctx, conn, "daily_count", key, "day"); err != nil {
		return nil, err
	}
	if s.ByHour, err = wideRow(ctx, conn, "hourly_count", key, "hour"); err != nil {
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

// CSV renders the stats as a tidy long-format table (dimension,bucket,count), suitable
// for download and analysis.
func CSV(s *Stats) (string, error) {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"dimension", "bucket", "count"})
	_ = w.Write([]string{"total", "", strconv.Itoa(s.Total)})
	writeDim(w, "day", s.ByDay)
	writeDim(w, "hour", s.ByHour)
	writeDim(w, "useragent", s.ByAgent)
	writeDim(w, "country", s.ByCountry)
	w.Flush()
	return b.String(), w.Error()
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
