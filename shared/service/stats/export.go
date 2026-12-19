package stats

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
)

// Export tables: granular rows of a scope's statistics, for spreadsheets and other tools. The summary
// (Summarize) aggregates; an export lists. Humans only in "clicks", bots separately, as in the summary.
const (
	TableLinks      = "links"      // one row per link: metadata + clicks in the range
	TableDaily      = "daily"      // local date × link
	TableHourly     = "hourly"     // local hour × link
	TableBreakdowns = "breakdowns" // UTC day × link × dimension × value
)

// ExportTables lists the tables in export order.
var ExportTables = []string{TableLinks, TableDaily, TableHourly, TableBreakdowns}

// TableLevel is the plan statsLevel a table needs (as for the summary: 1 totals, 2 days, 3 hours and
// breakdowns). Unknown tables return 0 and ok=false.
func TableLevel(table string) (int, bool) {
	switch table {
	case TableLinks:
		return 1, true
	case TableDaily:
		return 2, true
	case TableHourly, TableBreakdowns:
		return 3, true
	}
	return 0, false
}

// Columns are a table's column names; the links table has a QR column at level 3 or with the qrStats switch.
func Columns(table string, level int, qrStats bool) []string {
	switch table {
	case TableLinks:
		cols := []string{"key", "target", "campaign", "status", "created_at", "clicks", "bots"}
		if level >= 3 || qrStats {
			cols = append(cols, "qr_scans")
		}
		return cols
	case TableDaily:
		return []string{"date", "key", "clicks", "bots"}
	case TableHourly:
		return []string{"hour", "key", "clicks", "bots", "qr_scans"} // QR scans recorded from migration 0035 on
	case TableBreakdowns:
		return []string{"date_utc", "key", "dimension", "value", "clicks"}
	}
	return nil
}

// ClampHistory moves q.From forward to the plan's history limit (q.HistoryDays, -1 = unlimited) and
// returns the new start date when it did ("" otherwise).
func ClampHistory(q *SummaryQuery) string {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	if q.HistoryDays < 0 {
		return ""
	}
	now := time.Now().In(q.Loc)
	earliest := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, q.Loc).AddDate(0, 0, -q.HistoryDays)
	clamped := ""
	if q.From.Before(earliest) {
		q.From = earliest
		clamped = earliest.Format(time.DateOnly)
	}
	if q.To.Before(q.From) {
		q.To = q.From
	}
	return clamped
}

// ExportTable streams one table of q's scope and range (call ClampHistory first) to emit, one row at a
// time in Columns order. Values are string, int or time.Time.
func ExportTable(ctx context.Context, q SummaryQuery, table string, level int, emit func(row []any) error) error {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var keys any
	if q.Keys != nil {
		keys = q.Keys
	}
	end := q.To.AddDate(0, 0, 1)
	args := []any{q.OrgID, q.CampaignID, q.NoCampaign, keys, q.Loc.String(),
		q.From.UTC().AddDate(0, 0, -1).Format(time.DateOnly), end.UTC().Format(time.DateOnly),
		q.From.Format("2006-01-02 15:04:05"), end.Format("2006-01-02 15:04:05")}
	with := "WITH " + scopeCTE + ", " + hoursCTE()
	days := []any{q.From.Format(time.DateOnly), q.To.Format(time.DateOnly)}

	var rows pgx.Rows
	switch table {
	case TableLinks:
		qr := "0"
		if level >= 3 || q.QRStats {
			qr = "COALESCE(qr.n, 0)"
		}
		rows, err = conn.Query(ctx, with+`, agg AS (
	SELECT key, GREATEST(sum(n - bots), 0)::int AS c, LEAST(sum(bots), sum(n))::int AS b FROM r GROUP BY key
), qr AS (
	SELECT d.key, sum(d.clicks)::int AS n FROM click_dim_daily d JOIN k ON k.key = d.key
	WHERE d.dim = 'source' AND d.value = 'qr' AND d.day BETWEEN $10::date AND $11::date GROUP BY d.key
)
SELECT s.key, s.target, COALESCE(c.name, ''), COALESCE(s.status, ''), s.created_at,
       COALESCE(agg.c, 0), COALESCE(agg.b, 0), `+qr+`
FROM shorturl s JOIN k ON k.key = s.key
LEFT JOIN campaign c ON c.id = s.campaign_id
LEFT JOIN agg ON agg.key = s.key
LEFT JOIN qr ON qr.key = s.key
ORDER BY 6 DESC, s.key`, append(args, days...)...)
	case TableDaily:
		rows, err = conn.Query(ctx, with+`
SELECT to_char(lt, 'YYYY-MM-DD') AS t, key, GREATEST(sum(n - bots), 0)::int, LEAST(sum(bots), sum(n))::int, 0
FROM r GROUP BY 1, 2 ORDER BY 1, 2`, args...)
	case TableHourly:
		rows, err = conn.Query(ctx, with+`, c AS (
	SELECT to_char(lt, 'YYYY-MM-DD HH24:00') AS t, key, GREATEST(sum(n - bots), 0)::int AS clicks, LEAST(sum(bots), sum(n))::int AS bots
	FROM r GROUP BY 1, 2
), qh AS (
	SELECT to_char(x.lt, 'YYYY-MM-DD HH24:00') AS t, x.key, sum(x.clicks)::int AS n
	FROM (SELECT h.key, ((h.at AT TIME ZONE 'UTC') AT TIME ZONE $5) AS lt, h.clicks FROM click_dim_hourly h JOIN k ON k.key = h.key
	      WHERE h.dim = 'source' AND h.value = 'qr' AND h.at >= $6::date AND h.at < $7::date + 1) x
	WHERE x.lt >= $8::timestamp AND x.lt < $9::timestamp GROUP BY 1, 2
)
SELECT c.t, c.key, c.clicks, c.bots, COALESCE(qh.n, 0) FROM c LEFT JOIN qh ON qh.t = c.t AND qh.key = c.key
ORDER BY 1, 2`, args...)
	case TableBreakdowns:
		rows, err = conn.Query(ctx, "WITH "+scopeCTE+`
SELECT to_char(d.day, 'YYYY-MM-DD'), d.key, d.dim, d.value, d.clicks FROM click_dim_daily d JOIN k ON k.key = d.key
WHERE d.day BETWEEN $5::date AND $6::date AND d.clicks > 0
ORDER BY d.day, d.key, d.dim, d.clicks DESC, d.value`, append(args[:4:4], days...)...)
	default:
		return fmt.Errorf("unknown export table %q", table)
	}
	if err != nil {
		return fmt.Errorf("failed to query %s export: %w", table, err)
	}
	defer rows.Close()
	cols := len(Columns(table, level, q.QRStats))
	for rows.Next() {
		var row []any
		switch table {
		case TableLinks:
			var key, target, campaign, status string
			var created time.Time
			var clicks, bots, qr int
			if err := rows.Scan(&key, &target, &campaign, &status, &created, &clicks, &bots, &qr); err != nil {
				return fmt.Errorf("failed to read links export: %w", err)
			}
			row = []any{key, target, campaign, status, created.In(q.Loc), clicks, bots, qr}
		case TableDaily, TableHourly:
			var t, key string
			var clicks, bots, qr int
			if err := rows.Scan(&t, &key, &clicks, &bots, &qr); err != nil {
				return fmt.Errorf("failed to read %s export: %w", table, err)
			}
			if clicks == 0 && bots == 0 {
				continue
			}
			row = []any{t, key, clicks, bots, qr}
		case TableBreakdowns:
			var day, key, dim, value string
			var clicks int
			if err := rows.Scan(&day, &key, &dim, &value, &clicks); err != nil {
				return fmt.Errorf("failed to read breakdowns export: %w", err)
			}
			row = []any{day, key, dim, value, clicks}
		}
		if err := emit(row[:cols]); err != nil {
			return err
		}
	}
	return rows.Err()
}
