package billing

import (
	"time"

	"github.com/lnk.by/shared/payment"
)

// Period is how often a subscription is billed.
type Period string

const (
	Month Period = "month"
	Year  Period = "year"
)

// Valid reports a known period.
func (p Period) Valid() bool { return p == Month || p == Year }

// AddTo moves t forward by one period.
func (p Period) AddTo(t time.Time) time.Time {
	t = t.UTC() // calendar arithmetic in UTC, so renewal dates don't depend on the server's time zone (DST)
	if p == Year {
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}

// Line kinds of a quote, in the order they are applied.
const (
	LineList       = "list"       // the catalog price for the period (monthly, or 12 × monthly for a year)
	LineAnnual     = "annual"     // the annual discount (system percent or the plan's own annual price)
	LineAdjustment = "adjustment" // a personal price (phase 4)
	LinePromo      = "promo"      // a promo code (phase 4)
	LineCap        = "cap"        // the combined-discount cap giving part of the discounts back
)

// Line is one step of a quote. AmountMinor is what the step adds (negative for a discount).
type Line struct {
	Kind        string `json:"kind"`
	AmountMinor int64  `json:"amountMinor"`
	Percent     int    `json:"percent,omitempty"`
	Code        string `json:"code,omitempty"` // promo code
}

// Quote is the price of one plan for one organization, currency and period at one moment: what the
// plans page shows, what checkout charges, and what a subscription locks until its renewal.
type Quote struct {
	Plan         int       `json:"plan"`
	PlanName     string    `json:"planName"`
	Currency     string    `json:"currency"`
	Period       Period    `json:"period"`
	Pricing      string    `json:"pricing"`      // fixed (plan_price) or composed (feature prices; phase 3)
	MonthlyMinor int64     `json:"monthlyMinor"` // the catalog monthly price
	ListMinor    int64     `json:"listMinor"`    // the list price for the period, after the annual rule
	Lines        []Line    `json:"lines"`
	AmountMinor  int64     `json:"amountMinor"` // what is charged per period
	ComputedAt   time.Time `json:"computedAt"`
}

// Money is the quote's final amount.
func (q Quote) Money() payment.Money {
	return payment.Money{AmountMinor: q.AmountMinor, Currency: q.Currency}
}

// Adjustment is a personal price for one organization (phase 4; always nil until then).
type Adjustment struct {
	Kind        string // percent | amount | fixed
	Percent     int
	AmountMinor int64
}

// Promo is a redeemed promo code that is still running and eligible (phase 4; always nil until then).
type Promo struct {
	Code    string
	Percent int
}

// PriceInput is everything the calculation needs; loading it is the caller's job.
type PriceInput struct {
	Plan         int
	PlanName     string
	Pricing      string
	Currency     string
	Period       Period
	MonthlyMinor int64
	// AnnualMinor is the plan's own annual price; nil = MonthlyMinor × 12 less AnnualDiscountPercent.
	AnnualMinor           *int64
	AnnualDiscountPercent int
	Adjustment            *Adjustment
	Promo                 *Promo
	// MaxCombinedDiscount caps the total discount (percent of the list price) when both an adjustment
	// and a promo apply; nil = no cap.
	MaxCombinedDiscount *int
	Now                 time.Time
}

// Calculate prices a plan (docs/BILLING.md, "Calculating the price"). Every percentage is applied in
// minor units and rounded half-up: the discount amount is rounded, and the price is what is left.
//
//  1. list price: monthly, or for a year the plan's annual price, else 12 × monthly less the discount;
//  2. adjustment: fixed replaces the price and ends the calculation; percent / amount reduce it;
//  3. promo: its percent off the result of step 2;
//  4. when both 2 and 3 apply, the total discount is capped at MaxCombinedDiscount % of the list price;
//  5. never below 0.
func Calculate(in PriceInput) Quote {
	q := Quote{
		Plan: in.Plan, PlanName: in.PlanName, Pricing: in.Pricing, Currency: in.Currency, Period: in.Period,
		MonthlyMinor: in.MonthlyMinor, ComputedAt: in.Now,
	}
	if q.Pricing == "" {
		q.Pricing = "fixed"
	}

	// 1. list price
	list := in.MonthlyMinor
	if in.Period == Year {
		full := in.MonthlyMinor * 12
		q.Lines = append(q.Lines, Line{Kind: LineList, AmountMinor: full})
		switch {
		case in.AnnualMinor != nil:
			list = *in.AnnualMinor
			if list != full {
				q.Lines = append(q.Lines, Line{Kind: LineAnnual, AmountMinor: list - full})
			}
		default:
			off := payment.PercentOf(full, in.AnnualDiscountPercent)
			list = full - off
			if off != 0 {
				q.Lines = append(q.Lines, Line{Kind: LineAnnual, AmountMinor: -off, Percent: in.AnnualDiscountPercent})
			}
		}
	} else {
		q.Lines = append(q.Lines, Line{Kind: LineList, AmountMinor: list})
	}
	if list < 0 {
		list = 0
	}
	q.ListMinor = list
	amount := list

	// 2. adjustment
	adjusted := false
	if a := in.Adjustment; a != nil {
		switch a.Kind {
		case "fixed":
			price := max(a.AmountMinor, 0)
			q.Lines = append(q.Lines, Line{Kind: LineAdjustment, AmountMinor: price - amount})
			q.AmountMinor = price
			return q
		case "percent":
			off := payment.PercentOf(amount, a.Percent)
			amount -= off
			q.Lines = append(q.Lines, Line{Kind: LineAdjustment, AmountMinor: -off, Percent: a.Percent})
			adjusted = true
		case "amount":
			off := min(max(a.AmountMinor, 0), amount)
			amount -= off
			q.Lines = append(q.Lines, Line{Kind: LineAdjustment, AmountMinor: -off})
			adjusted = true
		}
	}

	// 3. promo
	promoted := false
	if p := in.Promo; p != nil && p.Percent > 0 {
		off := payment.PercentOf(amount, p.Percent)
		amount -= off
		q.Lines = append(q.Lines, Line{Kind: LinePromo, AmountMinor: -off, Percent: p.Percent, Code: p.Code})
		promoted = true
	}

	// 4. the combined-discount cap (a single discount on its own is never capped)
	if adjusted && promoted && in.MaxCombinedDiscount != nil {
		maxOff := payment.PercentOf(list, *in.MaxCombinedDiscount)
		if off := list - amount; off > maxOff {
			q.Lines = append(q.Lines, Line{Kind: LineCap, AmountMinor: off - maxOff, Percent: *in.MaxCombinedDiscount})
			amount = list - maxOff
		}
	}

	// 5. never below 0
	q.AmountMinor = max(amount, 0)
	return q
}
