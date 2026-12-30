package stats

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
)

// Conversion reports (docs/CONVERSIONS.md): the funnel clicks → leads → sales and revenue per currency, for a
// scope and range like the summary's. Clicks come from click_event (humans only); conversions from
// conversion_event, whose rows carry the credited click's link and breakdown values, so the report doesn't
// depend on click_event's retention. Revenue is never converted between currencies.

// Conversion breakdown dimensions.
const (
	ConvDimLink     = "link"
	ConvDimCampaign = "campaign"
	ConvDimCountry  = "country"
	ConvDimDevice   = "device"
	ConvDimQR       = "qr"
)

// ConvDims are the breakdowns a conversion report has, in display order.
var ConvDims = []string{ConvDimLink, ConvDimCampaign, ConvDimCountry, ConvDimDevice, ConvDimQR}

// ValueUnattributed is the link (and campaign) of a conversion credited to no click; ValueNone a link
// without a campaign.
const (
	ValueUnattributed = "(unattributed)"
	ValueNone         = "(none)"
)

// Revenue is the money of one currency: sales, refunds (negative) and their sum, in minor units.
type Revenue struct {
	Currency string `json:"currency"`
	Sales    int64  `json:"sales"`
	Refunds  int64  `json:"refunds"`
	Net      int64  `json:"net"`
}

// ConvCounts is the funnel of one slice (the whole scope, a day, a breakdown value).
type ConvCounts struct {
	Clicks  int `json:"clicks"`
	Leads   int `json:"leads"`
	Sales   int `json:"sales"`
	Refunds int `json:"refunds"`
	// Revenue is the net (sales + refunds) per currency, minor units.
	Revenue map[string]int64 `json:"revenue"`
}

// ConvRow is one breakdown value.
type ConvRow struct {
	Value string `json:"value"`
	ConvCounts
}

// ConvDay is one local day.
type ConvDay struct {
	Date string `json:"date"`
	ConvCounts
}

// ConversionReport is GET /stats/conversions.
type ConversionReport struct {
	From        string `json:"from"`
	To          string `json:"to"`
	TZ          string `json:"tz"`
	HistoryFrom string `json:"historyFrom,omitempty"`
	ConvCounts
	// Unverified counts the conversions reported from browsers (lnkby.js), which anyone could have sent.
	Unverified int `json:"unverified"`
	// Customers is the number of distinct customers among the range's conversions.
	Customers  int                  `json:"customers"`
	Currencies []Revenue            `json:"currencies"`
	ByDay      []ConvDay            `json:"byDay"`
	Breakdowns map[string][]ConvRow `json:"breakdowns"`
}

// convScopeSQL selects the scope's conversions in [$6, $7) with the local day ($5) and the link's campaign.
// An unattributed conversion belongs to the organization: it is in the scope only when the scope is the whole
// organization (or the platform).
func convScopeSQL(s Scope) string {
	narrow := s.CampaignID != nil || s.NoCampaign || s.Keys != nil
	q := "WITH " + scopeCTE + `, v AS (
	SELECT ce.type, ce.key, sk.campaign_id, ce.country, ce.device, ce.qr, ce.amount, ce.currency, ce.verified, ce.customer,
	       (ce.ts AT TIME ZONE $5)::date AS d
	FROM conversion_event ce LEFT JOIN shorturl sk ON sk.key = ce.key
	WHERE ce.ts >= $6 AND ce.ts < $7 AND ($1::uuid IS NULL OR ce.org_id = $1)`
	if narrow {
		q += " AND ce.key IN (SELECT key FROM k)"
	}
	return q + "\n)"
}

// ConversionsOf builds the report of q (call ClampHistory first, or let it: HistoryFrom is set here).
func ConversionsOf(ctx context.Context, q SummaryQuery) (*ConversionReport, error) {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	out := &ConversionReport{TZ: q.Loc.String(), Currencies: []Revenue{}, ByDay: []ConvDay{}, Breakdowns: map[string][]ConvRow{}}
	out.HistoryFrom = ClampHistory(&q)
	out.From, out.To = q.From.Format(time.DateOnly), q.To.Format(time.DateOnly)
	out.Revenue = map[string]int64{}
	q.Filters = nil // conversions carry only some breakdown values; drill-down filters don't apply

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	acc := newConvAcc()
	if err := convClicks(ctx, conn, q, acc); err != nil {
		return nil, err
	}
	if err := convEvents(ctx, conn, q, acc, out); err != nil {
		return nil, err
	}
	acc.fill(out)
	return out, nil
}

// convAcc gathers counts by (dim, value); dim "" is the total, "day" the local days.
type convAcc struct {
	m map[[2]string]*ConvCounts
}

func newConvAcc() *convAcc { return &convAcc{m: map[[2]string]*ConvCounts{}} }

func (a *convAcc) at(dim, value string) *ConvCounts {
	k := [2]string{dim, value}
	c := a.m[k]
	if c == nil {
		c = &ConvCounts{Revenue: map[string]int64{}}
		a.m[k] = c
	}
	return c
}

// convClicks counts the scope's human clicks in total, per day and per breakdown value.
func convClicks(ctx context.Context, conn *pgxpool.Conn, q SummaryQuery, acc *convAcc) error {
	rows, err := conn.Query(ctx, clicksCTE(q.Scope)+`
SELECT d.dim, d.value, count(*)
FROM c LEFT JOIN k ON k.key = c.key
CROSS JOIN LATERAL (VALUES
	('', ''), ('day', c.lt::date::text), ('`+ConvDimLink+`', c.key::text),
	('`+ConvDimCampaign+`', COALESCE(k.campaign_id::text, '`+ValueNone+`')), ('`+ConvDimCountry+`', c.country::text),
	('`+ConvDimDevice+`', c.device::text), ('`+ConvDimQR+`', c.qr::text)
) AS d(dim, value)
WHERE NOT c.bot AND d.value IS NOT NULL
GROUP BY 1, 2`, clickArgs(q)...)
	if err != nil {
		return fmt.Errorf("failed to count clicks for conversions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var dim, value string
		var n int
		if err := rows.Scan(&dim, &value, &n); err != nil {
			return err
		}
		acc.at(dim, value).Clicks = n
	}
	return rows.Err()
}

// convEvents counts the scope's conversions and their money in total, per day and per breakdown value.
func convEvents(ctx context.Context, conn *pgxpool.Conn, q SummaryQuery, acc *convAcc, out *ConversionReport) error {
	args := clickArgs(q)[:7] // no filter argument
	rows, err := conn.Query(ctx, convScopeSQL(q.Scope)+`
SELECT d.dim, d.value, v.type, COALESCE(v.currency, ''), count(*), COALESCE(sum(v.amount), 0)::bigint
FROM v CROSS JOIN LATERAL (VALUES
	('', ''), ('day', v.d::text), ('`+ConvDimLink+`', COALESCE(v.key::text, '`+ValueUnattributed+`')),
	('`+ConvDimCampaign+`', CASE WHEN v.key IS NULL THEN '`+ValueUnattributed+`' ELSE COALESCE(v.campaign_id::text, '`+ValueNone+`') END),
	('`+ConvDimCountry+`', v.country::text), ('`+ConvDimDevice+`', v.device::text), ('`+ConvDimQR+`', v.qr::text)
) AS d(dim, value)
WHERE d.value IS NOT NULL
GROUP BY 1, 2, 3, 4`, args...)
	if err != nil {
		return fmt.Errorf("failed to count conversions: %w", err)
	}
	defer rows.Close()
	money := map[string]*Revenue{}
	for rows.Next() {
		var dim, value, typ, currency string
		var n int
		var sum int64
		if err := rows.Scan(&dim, &value, &typ, &currency, &n, &sum); err != nil {
			return err
		}
		c := acc.at(dim, value)
		switch typ {
		case "lead":
			c.Leads += n
		case "sale":
			c.Sales += n
		case "refund":
			c.Refunds += n
		}
		if currency != "" {
			c.Revenue[currency] += sum
			if dim == "" {
				r := money[currency]
				if r == nil {
					r = &Revenue{Currency: currency}
					money[currency] = r
				}
				if typ == "refund" {
					r.Refunds += sum
				} else {
					r.Sales += sum
				}
				r.Net += sum
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range money {
		out.Currencies = append(out.Currencies, *r)
	}
	sort.Slice(out.Currencies, func(i, j int) bool { return out.Currencies[i].Currency < out.Currencies[j].Currency })
	return conn.QueryRow(ctx, convScopeSQL(q.Scope)+`
SELECT count(*) FILTER (WHERE NOT v.verified), count(DISTINCT v.customer) FROM v`, args...).Scan(&out.Unverified, &out.Customers)
}

// fill copies the gathered counts into the report: total, days in order, breakdowns by clicks then sales.
func (a *convAcc) fill(out *ConversionReport) {
	if t, ok := a.m[[2]string{"", ""}]; ok {
		out.ConvCounts = *t
	}
	for _, dim := range ConvDims {
		out.Breakdowns[dim] = []ConvRow{}
	}
	for k, c := range a.m {
		switch dim, value := k[0], k[1]; dim {
		case "":
		case "day":
			out.ByDay = append(out.ByDay, ConvDay{Date: value, ConvCounts: *c})
		default:
			out.Breakdowns[dim] = append(out.Breakdowns[dim], ConvRow{Value: value, ConvCounts: *c})
		}
	}
	sort.Slice(out.ByDay, func(i, j int) bool { return out.ByDay[i].Date < out.ByDay[j].Date })
	for _, rows := range out.Breakdowns {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Sales != rows[j].Sales {
				return rows[i].Sales > rows[j].Sales
			}
			if rows[i].Leads != rows[j].Leads {
				return rows[i].Leads > rows[j].Leads
			}
			if rows[i].Clicks != rows[j].Clicks {
				return rows[i].Clicks > rows[j].Clicks
			}
			return rows[i].Value < rows[j].Value
		})
	}
	for dim, rows := range out.Breakdowns {
		if len(rows) > maxConvRows {
			out.Breakdowns[dim] = rows[:maxConvRows]
		}
	}
}

// maxConvRows bounds each breakdown (the busiest first).
const maxConvRows = 100

// ConversionCSVHeader is the export's header row.
var ConversionCSVHeader = []string{"timestamp", "type", "event", "link", "campaign_id", "amount_minor", "currency", "invoice_id",
	"source", "verified", "country", "device", "qr", "click_timestamp"}

// ExportConversions streams the scope's conversions in the range (oldest first) as CSV rows to emit. The
// customer is never exported (only its hash is stored).
func ExportConversions(ctx context.Context, q SummaryQuery, emit func(row []string) error) error {
	if q.Loc == nil {
		q.Loc = time.UTC
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	narrow := ""
	if q.CampaignID != nil || q.NoCampaign || q.Keys != nil {
		narrow = " AND ce.key IN (SELECT key FROM k)"
	}
	rows, err := conn.Query(ctx, "WITH "+scopeCTE+`
SELECT ce.ts, ce.type, ce.event_name, COALESCE(ce.key, ''), COALESCE(sk.campaign_id::text, ''), ce.amount, COALESCE(ce.currency, ''),
	COALESCE(ce.invoice_id, ''), ce.source, ce.verified, COALESCE(ce.country, ''), COALESCE(ce.device, ''), COALESCE(ce.qr, ''), ce.click_ts
FROM conversion_event ce LEFT JOIN shorturl sk ON sk.key = ce.key
WHERE ce.ts >= $6 AND ce.ts < $7 AND ($1::uuid IS NULL OR ce.org_id = $1) AND $5::text IS NOT NULL`+narrow+`
ORDER BY ce.ts`, clickArgs(q)[:7]...)
	if err != nil {
		return fmt.Errorf("failed to export conversions: %w", err)
	}
	defer rows.Close()
	if err := emit(ConversionCSVHeader); err != nil {
		return err
	}
	for rows.Next() {
		var ts time.Time
		var typ, event, key, campaign, currency, invoice, source, country, device, qr string
		var amount *int64
		var verified bool
		var clickTS *time.Time
		if err := rows.Scan(&ts, &typ, &event, &key, &campaign, &amount, &currency, &invoice, &source, &verified, &country, &device, &qr, &clickTS); err != nil {
			return err
		}
		amt, cts := "", ""
		if amount != nil {
			amt = strconv.FormatInt(*amount, 10)
		}
		if clickTS != nil {
			cts = clickTS.In(q.Loc).Format(time.RFC3339)
		}
		if err := emit([]string{ts.In(q.Loc).Format(time.RFC3339), typ, csvSafe(event), key, campaign, amt, currency, csvSafe(invoice),
			source, strconv.FormatBool(verified), country, device, csvSafe(qr), cts}); err != nil {
			return err
		}
	}
	return rows.Err()
}

// csvSafe defuses a caller-supplied value a spreadsheet would run as a formula.
func csvSafe(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@' || s[0] == '\t' || s[0] == '\r') {
		return "'" + s
	}
	return s
}
