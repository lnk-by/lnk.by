package stats

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
)

// Export tables: granular rows of a scope's statistics, for spreadsheets and other tools. The summary
// (Summarize) aggregates; an export lists. Humans only in "clicks", bots separately, as in the summary.
const (
	TableLinks      = "links"      // one row per link: metadata + clicks in the range
	TableDaily      = "daily"      // local date × link
	TableHourly     = "hourly"     // local hour × link
	TableBreakdowns = "breakdowns" // local date × link × dimension × value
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
// visitors and returning count as the summary does (docs/CLICK_EVENTS.md, "Visitors"), per row: the
// distinct visitors of the row's human clicks, and of those, the ones first seen in the scope on an
// earlier day of their counting period. Rows don't add up: a visitor of two links or days is in both.
func Columns(table string, level int, qrStats bool) []string {
	switch table {
	case TableLinks:
		cols := []string{"key", "target", "campaign", "status", "created_at", "clicks", "bots"}
		if level >= 3 || qrStats {
			cols = append(cols, "qr_scans")
		}
		return append(cols, "visitors", "returning")
	case TableDaily:
		return []string{"date", "key", "clicks", "bots", "visitors", "returning"}
	case TableHourly:
		return []string{"hour", "key", "clicks", "bots", "qr_scans", "visitors", "returning"}
	case TableBreakdowns:
		return []string{"date", "key", "dimension", "value", "clicks", "visitors"}
	}
	return nil
}

// firstSeenCTE is ", fs AS (…)": each visitor of the scope with the local date it was first seen, looking
// back to the start of the earliest counting period overlapping the range (the argument it appends).
func firstSeenCTE(ctx context.Context, conn *pgxpool.Conn, q SummaryQuery, args []any) (string, []any, error) {
	_, lookback, err := visitorSpans(ctx, conn, q.OrgID, args[5].(time.Time), args[6].(time.Time))
	if err != nil {
		return "", nil, err
	}
	keyFilter := ""
	if q.CampaignID != nil || q.NoCampaign || q.Keys != nil {
		keyFilter = " AND e.key IN (SELECT key FROM k)"
	}
	return `, fs AS (
	SELECT e.visitor, min((e.ts AT TIME ZONE $5)::date) AS first_day
	FROM click_event e
	WHERE e.ts >= $` + fmt.Sprint(len(args)+1) + ` AND e.ts < $7 AND ($1::uuid IS NULL OR e.org_id = $1) AND NOT e.bot AND e.visitor IS NOT NULL` + keyFilter + `
	GROUP BY e.visitor
), cv AS (
	SELECT c.*, CASE WHEN NOT c.bot THEN c.visitor END AS hv, (NOT c.bot AND fs.first_day < c.lt::date) AS ret
	FROM c LEFT JOIN fs ON fs.visitor = c.visitor
)`, append(args, lookback), nil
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

	fs, args, err := firstSeenCTE(ctx, conn, q, clickArgs(q))
	if err != nil {
		return err
	}
	with := clicksCTE(q.Scope) + fs
	visitorCols := "count(DISTINCT hv)::int, (count(DISTINCT hv) FILTER (WHERE ret))::int"
	var rows pgx.Rows
	switch table {
	case TableLinks:
		qr := "0"
		if level >= 3 || q.QRStats {
			qr = "COALESCE(agg.q, 0)"
		}
		// every link of the scope, also those without clicks in the range
		rows, err = conn.Query(ctx, with+`, agg AS (
	SELECT key, count(*) FILTER (WHERE NOT bot)::int AS c, count(*) FILTER (WHERE bot)::int AS b,
	       count(*) FILTER (WHERE NOT bot AND qr IS NOT NULL)::int AS q,
	       count(DISTINCT hv)::int AS v, (count(DISTINCT hv) FILTER (WHERE ret))::int AS r
	FROM cv GROUP BY key
)
SELECT s.key, s.target, COALESCE(cp.name, ''), COALESCE(s.status, ''), s.created_at,
       COALESCE(agg.c, 0), COALESCE(agg.b, 0), `+qr+`, COALESCE(agg.v, 0), COALESCE(agg.r, 0)
FROM shorturl s JOIN k ON k.key = s.key
LEFT JOIN campaign cp ON cp.id = s.campaign_id
LEFT JOIN agg ON agg.key = s.key
ORDER BY 6 DESC, s.key`, args...)
	case TableDaily, TableHourly:
		format := "YYYY-MM-DD"
		if table == TableHourly {
			format = "YYYY-MM-DD HH24:00"
		}
		rows, err = conn.Query(ctx, with+`
SELECT to_char(lt, '`+format+`'), key, count(*) FILTER (WHERE NOT bot)::int, count(*) FILTER (WHERE bot)::int,
       count(*) FILTER (WHERE NOT bot AND qr IS NOT NULL)::int, `+visitorCols+`
FROM cv GROUP BY 1, 2 ORDER BY 1, 2`, args...)
	case TableBreakdowns:
		rows, err = conn.Query(ctx, with+`
SELECT to_char(c.lt, 'YYYY-MM-DD') AS day, c.key, d.dim, d.value, count(*)::int AS n, count(DISTINCT c.visitor)::int
FROM c `+dimsLateral+`
WHERE NOT c.bot AND d.value IS NOT NULL AND ($`+fmt.Sprint(len(args)+1)+`::bool OR d.dim <> '`+DimCity+`')
GROUP BY 1, 2, 3, 4 ORDER BY 1, 2, 3, n DESC, 4`, append(args, q.CityStats)...)
	default:
		return fmt.Errorf("unknown export table %q", table)
	}
	if err != nil {
		return fmt.Errorf("failed to query %s export: %w", table, err)
	}
	defer rows.Close()
	qrCol := level >= 3 || q.QRStats
	for rows.Next() {
		var row []any
		switch table {
		case TableLinks:
			var key, target, campaign, status string
			var created time.Time
			var clicks, bots, qr, visitors, returning int
			if err := rows.Scan(&key, &target, &campaign, &status, &created, &clicks, &bots, &qr, &visitors, &returning); err != nil {
				return fmt.Errorf("failed to read links export: %w", err)
			}
			row = []any{key, target, campaign, status, created.In(q.Loc), clicks, bots}
			if qrCol {
				row = append(row, qr)
			}
			row = append(row, visitors, returning)
		case TableDaily, TableHourly:
			var t, key string
			var clicks, bots, qr, visitors, returning int
			if err := rows.Scan(&t, &key, &clicks, &bots, &qr, &visitors, &returning); err != nil {
				return fmt.Errorf("failed to read %s export: %w", table, err)
			}
			if clicks == 0 && bots == 0 {
				continue
			}
			if table == TableHourly {
				row = []any{t, key, clicks, bots, qr, visitors, returning}
			} else {
				row = []any{t, key, clicks, bots, visitors, returning}
			}
		case TableBreakdowns:
			var day, key, dim, value string
			var clicks, visitors int
			if err := rows.Scan(&day, &key, &dim, &value, &clicks, &visitors); err != nil {
				return fmt.Errorf("failed to read breakdowns export: %w", err)
			}
			row = []any{day, key, dim, value, clicks, visitors}
		}
		if err := emit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}
