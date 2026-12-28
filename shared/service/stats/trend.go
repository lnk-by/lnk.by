package stats

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DimSeries is one breakdown over time ("any breakdown over time", docs/ANALYTICS.md): the top values of a
// dimension per local date (and per local date and hour for short ranges), the rest summed into (other).
type DimSeries struct {
	Dim string `json:"dim"`
	// Values are the charted values, busiest first; ValueOther last when the remaining values have clicks.
	Values []string                  `json:"values"`
	Totals map[string]int            `json:"totals"` // value -> clicks in the range
	ByDay  map[string]map[string]int `json:"byDay"`  // value -> local date -> clicks
	// ByHourDate is value -> local date -> [24] clicks, for ranges of up to SeriesHourDays days.
	ByHourDate map[string]map[string][]int `json:"byHourDate,omitempty"`
}

// Bounds of a DimSeries.
const (
	DefaultSeriesTop = 5
	MaxSeriesTop     = 10
	SeriesHourDays   = 7
)

// dimSeries computes the DimSeries of dim (a key of dimExprs) over the clicks c of with/args, humans only.
func dimSeries(ctx context.Context, conn *pgxpool.Conn, with string, args []any, dim string, top int, hours bool) (*DimSeries, error) {
	expr, ok := dimExprs[dim]
	if !ok {
		return nil, fmt.Errorf("unknown dimension %q", dim)
	}
	if top <= 0 {
		top = DefaultSeriesTop
	}
	top = min(top, MaxSeriesTop)
	// expr is whitelisted SQL (dimExprs), never request text
	rows, err := conn.Query(ctx, with+`
SELECT `+expr+` AS v, lt::date, extract(hour FROM lt)::int, count(*)::int
FROM c WHERE NOT bot AND `+expr+` IS NOT NULL
GROUP BY 1, 2, 3`, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query the %s series: %w", dim, err)
	}
	defer rows.Close()
	type cell struct {
		value, date string
		hour, n     int
	}
	var cells []cell
	totals := map[string]int{}
	for rows.Next() {
		var c cell
		var day time.Time
		if err := rows.Scan(&c.value, &day, &c.hour, &c.n); err != nil {
			return nil, fmt.Errorf("failed to read the %s series: %w", dim, err)
		}
		c.date = day.Format(time.DateOnly)
		totals[c.value] += c.n
		cells = append(cells, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	values := make([]string, 0, len(totals))
	for v := range totals {
		values = append(values, v)
	}
	sort.Slice(values, func(i, j int) bool {
		a, b := values[i], values[j]
		return totals[a] > totals[b] || (totals[a] == totals[b] && a < b)
	})
	kept := map[string]bool{}
	for _, v := range values {
		if len(kept) == top {
			break
		}
		if v != ValueOther {
			kept[v] = true
		}
	}
	out := &DimSeries{Dim: dim, Values: []string{}, Totals: map[string]int{}, ByDay: map[string]map[string]int{}}
	if hours {
		out.ByHourDate = map[string]map[string][]int{}
	}
	for _, c := range cells {
		v := c.value
		if !kept[v] {
			v = ValueOther
		}
		out.Totals[v] += c.n
		if out.ByDay[v] == nil {
			out.ByDay[v] = map[string]int{}
		}
		out.ByDay[v][c.date] += c.n
		if hours {
			if out.ByHourDate[v] == nil {
				out.ByHourDate[v] = map[string][]int{}
			}
			if out.ByHourDate[v][c.date] == nil {
				out.ByHourDate[v][c.date] = make([]int, 24)
			}
			out.ByHourDate[v][c.date][c.hour] += c.n
		}
	}
	for _, v := range values {
		if kept[v] {
			out.Values = append(out.Values, v)
		}
	}
	if out.Totals[ValueOther] > 0 {
		out.Values = append(out.Values, ValueOther)
	}
	return out, nil
}
