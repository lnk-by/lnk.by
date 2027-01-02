package conversion

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/clickid"
	"github.com/lnk.by/shared/service/entitlement"
)

// Type is a conversion's kind.
type Type string

const (
	TypeLead   Type = "lead"
	TypeSale   Type = "sale"
	TypeRefund Type = "refund"
)

// Source is who reported a conversion.
type Source string

const (
	SourceServer  Source = "server"  // the customer's backend, with an API token: verified
	SourceBrowser Source = "browser" // lnkby.js with a publishable key: anyone can send it, so unverified
)

// Input limits.
const (
	MaxEventNameLen  = 64
	MaxCustomerIDLen = 256
	MaxInvoiceIDLen  = 128
	MaxRefundIDLen   = 64
	// MaxAmount bounds an amount in minor units (10^15: ten trillion dollars in cents).
	MaxAmount = 1_000_000_000_000_000
	// FutureSkew is how far ahead of the server clock a reported timestamp may be.
	FutureSkew = 5 * time.Minute
)

// Lead is a POST /track/lead body: a sign-up or another non-monetary goal.
type Lead struct {
	ClickID    string     `json:"clickId"`
	CustomerID string     `json:"customerId"`
	EventName  string     `json:"eventName"`
	Timestamp  *time.Time `json:"timestamp"`
}

// Sale is a POST /track/sale body. At least one of ClickID and CustomerID must lead to a click for the sale
// to be attributed; an unattributed sale is still stored and counted.
type Sale struct {
	ClickID    string     `json:"clickId"`
	CustomerID string     `json:"customerId"`
	Amount     *int64     `json:"amount"`   // minor units (cents), >= 0
	Currency   string     `json:"currency"` // ISO 4217
	InvoiceID  string     `json:"invoiceId"`
	EventName  string     `json:"eventName"`
	Timestamp  *time.Time `json:"timestamp"`
}

// Refund is a POST /track/refund body: it takes money back from the sale with InvoiceID.
type Refund struct {
	InvoiceID string `json:"invoiceId"`
	// RefundID tells several partial refunds of one invoice apart (and makes each idempotent); empty = one
	// refund per invoice.
	RefundID string `json:"refundId"`
	// Amount to refund in minor units (positive); nil = whatever is left of the sale.
	Amount    *int64     `json:"amount"`
	Timestamp *time.Time `json:"timestamp"`
}

// Result is what a track call recorded (or found already recorded).
type Result struct {
	ID         uuid.UUID `json:"id"`
	Type       Type      `json:"type"`
	Attributed bool      `json:"attributed"`
	Key        string    `json:"key,omitempty"`     // the credited short link
	ClickID    string    `json:"clickId,omitempty"` // the credited click
	// Duplicate: a conversion with the same dedupe key existed already; nothing was recorded or counted.
	Duplicate bool      `json:"duplicate"`
	Verified  bool      `json:"verified"`
	At        time.Time `json:"timestamp"`
}

// ErrUnknownClick: a server-side call named a click id the organization has no click for (yet: on AWS the
// click row is written asynchronously, so a call within seconds of the click may retry).
var ErrUnknownClick = fmt.Errorf("%w: unknown clickId", service.ErrNotFound)

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// click is a resolved click and the breakdown values a conversion copies from it.
type click struct {
	id                     int64
	ts                     time.Time
	key                    string
	country, device, qrRef *string
}

// env is what one track call works with.
type env struct {
	org      uuid.UUID
	source   Source
	settings Settings
}

func (e env) verified() bool { return e.source == SourceServer }

// within reports whether a conversion at at may be credited to a click at clickTS: not older than the window,
// and not (beyond clock skew) before the click.
func (e env) within(clickTS, at time.Time) bool {
	return !clickTS.After(at.Add(FutureSkew)) && at.Sub(clickTS) <= time.Duration(e.settings.WindowDays)*24*time.Hour
}

// TrackLead records a lead for org. With a click id (resolved within the window) the customer is attached to
// that click; without one, a customer already attached elsewhere is credited by the model.
func TrackLead(ctx context.Context, org uuid.UUID, in Lead, source Source, now time.Time) (*Result, error) {
	name, err := eventName(in.EventName, "lead")
	if err != nil {
		return nil, err
	}
	at, err := timestamp(in.Timestamp, now)
	if err != nil {
		return nil, err
	}
	customer, err := customerHash(org, in.CustomerID)
	if err != nil {
		return nil, err
	}
	cid, err := parseClickID(in.ClickID)
	if err != nil {
		return nil, err
	}
	var dedupe string
	switch {
	case customer != nil:
		dedupe = "lead:" + name + ":" + hex.EncodeToString(customer)[:32]
	case cid != 0:
		dedupe = "lead:" + name + ":c" + clickid.Format(cid)
	default:
		return nil, fmt.Errorf("%w: a lead needs a customerId or a clickId", service.ErrValidation)
	}
	return track(ctx, org, source, now, func(ctx context.Context, tx pgx.Tx, e env) (*row, error) {
		credited, err := attribute(ctx, tx, e, cid, customer, at, true)
		if err != nil {
			return nil, err
		}
		return &row{typ: TypeLead, name: name, at: at, click: credited, customer: customer, dedupe: dedupe}, nil
	})
}

// TrackSale records a sale for org, credited to the click it names or to its customer's attributed click.
func TrackSale(ctx context.Context, org uuid.UUID, in Sale, source Source, now time.Time) (*Result, error) {
	name, err := eventName(in.EventName, "sale")
	if err != nil {
		return nil, err
	}
	at, err := timestamp(in.Timestamp, now)
	if err != nil {
		return nil, err
	}
	customer, err := customerHash(org, in.CustomerID)
	if err != nil {
		return nil, err
	}
	cid, err := parseClickID(in.ClickID)
	if err != nil {
		return nil, err
	}
	switch {
	case in.Amount == nil:
		return nil, fmt.Errorf("%w: amount is required (minor units, e.g. cents)", service.ErrValidation)
	case *in.Amount < 0:
		return nil, fmt.Errorf("%w: amount must not be negative; report a refund with POST /track/refund", service.ErrValidation)
	case *in.Amount > MaxAmount:
		return nil, fmt.Errorf("%w: amount is too large", service.ErrValidation)
	}
	currency := strings.ToUpper(strings.TrimSpace(in.Currency))
	if !currencyPattern.MatchString(currency) {
		return nil, fmt.Errorf("%w: currency must be a three-letter ISO 4217 code", service.ErrValidation)
	}
	invoice, err := identifier(in.InvoiceID, "invoiceId", MaxInvoiceIDLen, true)
	if err != nil {
		return nil, err
	}
	amount := *in.Amount
	return track(ctx, org, source, now, func(ctx context.Context, tx pgx.Tx, e env) (*row, error) {
		credited, err := attribute(ctx, tx, e, cid, customer, at, false)
		if err != nil {
			return nil, err
		}
		return &row{typ: TypeSale, name: name, at: at, click: credited, customer: customer, amount: &amount, currency: currency,
			invoice: invoice, dedupe: "sale:" + invoice}, nil
	})
}

// TrackRefund records a refund of the sale with the invoice id: a row with a negative amount, credited to the
// same click as the sale. Refunds of one sale never add up to more than the sale.
func TrackRefund(ctx context.Context, org uuid.UUID, in Refund, source Source, now time.Time) (*Result, error) {
	invoice, err := identifier(in.InvoiceID, "invoiceId", MaxInvoiceIDLen, true)
	if err != nil {
		return nil, err
	}
	refundID, err := identifier(in.RefundID, "refundId", MaxRefundIDLen, false)
	if err != nil {
		return nil, err
	}
	if refundID == "" {
		refundID = "full"
	}
	at, err := timestamp(in.Timestamp, now)
	if err != nil {
		return nil, err
	}
	if in.Amount != nil && (*in.Amount <= 0 || *in.Amount > MaxAmount) {
		return nil, fmt.Errorf("%w: a refund amount must be positive (minor units)", service.ErrValidation)
	}
	return track(ctx, org, source, now, func(ctx context.Context, tx pgx.Tx, e env) (*row, error) {
		var sale row
		var saleID uuid.UUID
		var c click
		var key *string
		var clickID *int64
		var clickTS *time.Time
		var amount int64
		var refunded int64
		err := tx.QueryRow(ctx, `SELECT s.id, s.event_name, s.key, s.click_id, s.click_ts, s.country, s.device, s.qr, s.customer, s.amount, s.currency,
				COALESCE((SELECT -sum(r.amount) FROM conversion_event r WHERE r.refund_of = s.id), 0)
			FROM conversion_event s WHERE s.org_id = $1 AND s.dedupe_key = $2 FOR UPDATE`, e.org, "sale:"+invoice).
			Scan(&saleID, &sale.name, &key, &clickID, &clickTS, &c.country, &c.device, &c.qrRef, &sale.customer, &amount, &sale.currency, &refunded)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("%w: no sale with invoiceId %q", service.ErrNotFound, invoice)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read the sale: %w", err)
		}
		left := amount - refunded
		refund := left
		if in.Amount != nil {
			refund = *in.Amount
		}
		if refund > left || refund <= 0 {
			return nil, fmt.Errorf("%w: refund of %d exceeds what is left of the sale (%d)", errRefundTooLarge, refund, left)
		}
		if key != nil && clickID != nil && clickTS != nil {
			c.key, c.id, c.ts = *key, *clickID, *clickTS
			sale.click = &c
		}
		neg := -refund
		return &row{typ: TypeRefund, name: sale.name, at: at, click: sale.click, customer: sale.customer, amount: &neg, currency: sale.currency,
			invoice: invoice, refundOf: &saleID, dedupe: "refund:" + invoice + ":" + refundID}, nil
	})
}

// errRefundTooLarge is a refund above what is left of its sale (400). A repeated refund with the same
// refundId is a duplicate, found before this check.
var errRefundTooLarge = fmt.Errorf("%w: refund too large", service.ErrValidation)

// row is one conversion_event to write.
type row struct {
	typ      Type
	name     string
	at       time.Time
	click    *click
	customer []byte
	amount   *int64
	currency string
	invoice  string
	refundOf *uuid.UUID
	dedupe   string
}

// track runs one track call in a transaction: plan check, settings, the caller's build (attribution), a
// duplicate check on the dedupe key, the insert and the monthly count. A duplicate rolls everything back
// (a customer attached by the repeated call stays as the first call left it) and returns the existing row.
func track(ctx context.Context, org uuid.UUID, source Source, now time.Time, build func(ctx context.Context, tx pgx.Tx, e env) (*row, error)) (*Result, error) {
	ent, err := entitlement.ForOrg(ctx, org)
	if err != nil {
		return nil, err
	}
	if ent.ConversionsMonthly == 0 {
		return nil, fmt.Errorf("%w: conversion tracking is not available on plan %d", service.ErrForbidden, ent.Plan)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	s, err := getSettings(ctx, tx, org)
	if err != nil {
		return nil, err
	}
	e := env{org: org, source: source, settings: s}
	r, err := build(ctx, tx, e)
	if err != nil {
		return nil, err
	}
	if existing, err := findDuplicate(ctx, tx, org, r.dedupe); err != nil || existing != nil {
		return existing, err
	}
	id, err := uuid.NewV4()
	if err != nil {
		return nil, err
	}
	var key, country, device, qrRef *string
	var cid *int64
	var cts *time.Time
	if r.click != nil {
		key, cid, cts, country, device, qrRef = &r.click.key, &r.click.id, &r.click.ts, r.click.country, r.click.device, r.click.qrRef
	}
	var currency *string
	if r.currency != "" {
		currency = &r.currency
	}
	var invoice *string
	if r.invoice != "" {
		invoice = &r.invoice
	}
	// The credited link may have been deleted since the click: the conversion is then kept unattributed.
	var storedKey *string
	err = tx.QueryRow(ctx, `INSERT INTO conversion_event (id, org_id, type, event_name, ts, key, click_id, click_ts, country, device, qr,
			customer, amount, currency, invoice_id, refund_of, dedupe_key, source, verified)
		SELECT $1, $2, $3, $4, $5, s.key, CASE WHEN s.key IS NULL THEN NULL ELSE $7::bigint END, CASE WHEN s.key IS NULL THEN NULL ELSE $8::timestamptz END,
			$9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
		FROM (SELECT (SELECT key FROM shorturl WHERE key = $6::text) AS key) s
		ON CONFLICT (org_id, dedupe_key) DO NOTHING
		RETURNING key`,
		id, org, string(r.typ), r.name, r.at, key, cid, cts, country, device, qrRef, r.customer, r.amount, currency, invoice, r.refundOf, r.dedupe,
		string(source), e.verified()).Scan(&storedKey)
	if errors.Is(err, pgx.ErrNoRows) { // a concurrent call with the same dedupe key won
		_ = tx.Rollback(ctx)
		return findDuplicate(ctx, conn, org, r.dedupe)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to record the conversion: %w", err)
	}
	if err := reserve(ctx, tx, org, ent.ConversionsMonthly, ent.Plan, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit the conversion: %w", err)
	}
	res := &Result{ID: id, Type: r.typ, Verified: e.verified(), At: r.at}
	if storedKey != nil && r.click != nil {
		res.Attributed, res.Key, res.ClickID = true, *storedKey, clickid.Format(r.click.id)
	}
	return res, nil
}

// findDuplicate returns the conversion with the dedupe key as a duplicate Result, or nil when there is none.
func findDuplicate(ctx context.Context, q querier, org uuid.UUID, dedupe string) (*Result, error) {
	res := &Result{Duplicate: true}
	var typ string
	var key *string
	var cid *int64
	err := q.QueryRow(ctx, "SELECT id, type, key, click_id, verified, ts FROM conversion_event WHERE org_id = $1 AND dedupe_key = $2", org, dedupe).
		Scan(&res.ID, &typ, &key, &cid, &res.Verified, &res.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look for a duplicate conversion: %w", err)
	}
	res.Type = Type(typ)
	if key != nil {
		res.Attributed, res.Key = true, *key
	}
	if cid != nil {
		res.ClickID = clickid.Format(*cid)
	}
	return res, nil
}

// attribute decides the click a conversion at at is credited to (nil = unattributed). cid is the click id the
// call carried (0 = none), customer the hashed customer id (nil = none). The carried click, when it lies in
// the window, is attached to the customer first; then the customer's first or last click (the model) is
// credited, falling back to the other one when the chosen click is outside the window. lead marks the
// customer's first lead time.
func attribute(ctx context.Context, tx pgx.Tx, e env, cid int64, customer []byte, at time.Time, lead bool) (*click, error) {
	var carried *click
	if cid != 0 {
		c, err := findClick(ctx, tx, e.org, cid)
		if err != nil {
			return nil, err
		}
		switch {
		case c == nil && e.source == SourceServer:
			return nil, ErrUnknownClick
		case c != nil && e.within(c.ts, at):
			carried = c
		}
	}
	if customer == nil {
		return carried, nil
	}
	first, last, err := upsertCustomer(ctx, tx, e.org, customer, carried, at, lead)
	if err != nil || first == nil {
		return carried, err
	}
	pick, other := last, first
	if e.settings.Model == ModelFirst {
		pick, other = first, last
	}
	for _, c := range []*click{pick, other} {
		if !e.within(c.ts, at) {
			continue
		}
		if carried != nil && c.id == carried.id {
			return carried, nil
		}
		if err := clickDims(ctx, tx, e.org, c); err != nil {
			return nil, err
		}
		return c, nil
	}
	return nil, nil
}

// findClick looks a click of org up by id; nil when there is none. The id's embedded second narrows the
// search to one or two monthly partitions.
func findClick(ctx context.Context, q querier, org uuid.UUID, id int64) (*click, error) {
	t := clickid.Time(id)
	c := &click{id: id}
	err := q.QueryRow(ctx, `SELECT key, ts, country, device, qr FROM click_event
		WHERE click_id = $1 AND org_id = $2 AND ts >= $3 AND ts < $4 LIMIT 1`, id, org, t.Add(-clickid.Margin), t.Add(clickid.Margin)).
		Scan(&c.key, &c.ts, &c.country, &c.device, &c.qrRef)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look the click up: %w", err)
	}
	return c, nil
}

// clickDims fills a customer's stored click with its breakdown values, when its row is still kept (retention
// may have dropped it; the conversion is then credited to the link without them).
func clickDims(ctx context.Context, q querier, org uuid.UUID, c *click) error {
	found, err := findClick(ctx, q, org, c.id)
	if err != nil {
		return err
	}
	if found != nil {
		c.country, c.device, c.qrRef = found.country, found.device, found.qrRef
	}
	return nil
}

// upsertCustomer attaches carried (may be nil) to the customer and returns the customer's first and last
// clicks (nil, nil: a customer never attached to a click).
func upsertCustomer(ctx context.Context, tx pgx.Tx, org uuid.UUID, customer []byte, carried *click, at time.Time, lead bool) (first, last *click, err error) {
	var leadAt *time.Time
	if lead {
		leadAt = &at
	}
	first, last = &click{}, &click{}
	if carried == nil {
		err = tx.QueryRow(ctx, `UPDATE conversion_customer SET lead_at = COALESCE(lead_at, $3), updated_at = now()
			WHERE org_id = $1 AND customer = $2
			RETURNING first_click_id, first_click_ts, first_key, last_click_id, last_click_ts, last_key`, org, customer, leadAt).
			Scan(&first.id, &first.ts, &first.key, &last.id, &last.ts, &last.key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, nil
		}
	} else {
		err = tx.QueryRow(ctx, `INSERT INTO conversion_customer AS c (org_id, customer, first_click_id, first_click_ts, first_key,
				last_click_id, last_click_ts, last_key, lead_at)
			VALUES ($1, $2, $3, $4, $5, $3, $4, $5, $6)
			ON CONFLICT (org_id, customer) DO UPDATE SET
				first_click_id = CASE WHEN EXCLUDED.first_click_ts < c.first_click_ts THEN EXCLUDED.first_click_id ELSE c.first_click_id END,
				first_key      = CASE WHEN EXCLUDED.first_click_ts < c.first_click_ts THEN EXCLUDED.first_key ELSE c.first_key END,
				first_click_ts = LEAST(c.first_click_ts, EXCLUDED.first_click_ts),
				last_click_id  = CASE WHEN EXCLUDED.last_click_ts > c.last_click_ts THEN EXCLUDED.last_click_id ELSE c.last_click_id END,
				last_key       = CASE WHEN EXCLUDED.last_click_ts > c.last_click_ts THEN EXCLUDED.last_key ELSE c.last_key END,
				last_click_ts  = GREATEST(c.last_click_ts, EXCLUDED.last_click_ts),
				lead_at        = COALESCE(c.lead_at, EXCLUDED.lead_at),
				updated_at     = now()
			RETURNING first_click_id, first_click_ts, first_key, last_click_id, last_click_ts, last_key`,
			org, customer, carried.id, carried.ts, carried.key, leadAt).
			Scan(&first.id, &first.ts, &first.key, &last.id, &last.ts, &last.key)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to attach the customer: %w", err)
	}
	return first, last, nil
}

// reserve counts one conversion in now's month, refusing at limit (-1 = unlimited). One statement, so
// concurrent calls can't overrun the allowance; inside the conversion's transaction, so a refused or failed
// call counts nothing.
func reserve(ctx context.Context, tx pgx.Tx, org uuid.UUID, limit, plan int, now time.Time) error {
	var used int
	err := tx.QueryRow(ctx, `INSERT INTO conversion_usage (organization_id, month, conversions) VALUES ($1, $2, 1)
		ON CONFLICT (organization_id, month) DO UPDATE SET conversions = conversion_usage.conversions + 1, updated_at = now()
		WHERE $3::int < 0 OR conversion_usage.conversions < $3::int
		RETURNING conversions`, org, Month(now), limit).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: conversion quota of %d a month reached for plan %d", service.ErrForbidden, limit, plan)
	}
	if err != nil {
		return fmt.Errorf("failed to count the conversion: %w", err)
	}
	return nil
}

// Month is the first day of t's calendar month in UTC (the quota period).
func Month(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// Used returns the conversions org recorded in now's month.
func Used(ctx context.Context, org uuid.UUID, now time.Time) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	err = conn.QueryRow(ctx, "SELECT COALESCE((SELECT conversions FROM conversion_usage WHERE organization_id = $1 AND month = $2), 0)", org, Month(now)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("failed to read conversion usage: %w", err)
	}
	return n, nil
}

// customerHash pseudonymizes an external customer id per organization (nil for none). Only the hash is
// stored: the same id links a lead to later sales, but the id itself (often an email) never reaches the
// database. It is not anonymization: anyone holding the id can recompute the hash.
func customerHash(org uuid.UUID, id string) ([]byte, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	if len(id) > MaxCustomerIDLen {
		return nil, fmt.Errorf("%w: customerId may be at most %d bytes", service.ErrValidation, MaxCustomerIDLen)
	}
	h := sha256.New()
	h.Write(org.Bytes())
	h.Write([]byte{0})
	h.Write([]byte(id))
	return h.Sum(nil), nil
}

func parseClickID(s string) (int64, error) {
	if strings.TrimSpace(s) == "" {
		return 0, nil
	}
	id, ok := clickid.Parse(s)
	if !ok {
		return 0, fmt.Errorf("%w: clickId is not a click id (the lnk_cid parameter's value)", service.ErrValidation)
	}
	return id, nil
}

// eventName cleans a caller's event name (def when empty): printable, at most MaxEventNameLen characters.
func eventName(s, def string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, nil
	}
	if utf8.RuneCountInString(s) > MaxEventNameLen || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fmt.Errorf("%w: eventName must be printable and at most %d characters", service.ErrValidation, MaxEventNameLen)
	}
	return s, nil
}

// identifier checks an invoice / refund id: printable ASCII without spaces, at most n bytes.
func identifier(s, field string, n int, required bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		if required {
			return "", fmt.Errorf("%w: %s is required", service.ErrValidation, field)
		}
		return "", nil
	}
	if len(s) > n || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%w: %s must be at most %d printable ASCII characters without spaces", service.ErrValidation, field, n)
	}
	return s, nil
}

// timestamp is the conversion's time: the caller's (not in the future beyond FutureSkew, not older than the
// longest window) or now.
func timestamp(t *time.Time, now time.Time) (time.Time, error) {
	if t == nil || t.IsZero() {
		return now.UTC(), nil
	}
	if t.After(now.Add(FutureSkew)) {
		return time.Time{}, fmt.Errorf("%w: timestamp is in the future", service.ErrValidation)
	}
	if now.Sub(*t) > MaxWindowDays*24*time.Hour {
		return time.Time{}, fmt.Errorf("%w: timestamp is older than %d days", service.ErrValidation, MaxWindowDays)
	}
	return t.UTC(), nil
}
