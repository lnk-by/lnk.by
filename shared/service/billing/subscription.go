package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/referral"
)

// FreePlan is where an organization goes when it cancels or its payments keep failing.
const FreePlan = 0

// Subscription statuses.
const (
	StatusTrialing = "trialing" // phase 4
	StatusActive   = "active"
	StatusPastDue  = "past_due"
	StatusCanceled = "canceled"
)

// Payment kinds.
const (
	KindInitial   = "initial"
	KindRenewal   = "renewal"
	KindProration = "proration"
	KindRefund    = "refund"
)

// ErrPaymentFailed: the provider declined a charge.
var ErrPaymentFailed = errors.New("payment failed")

// --- the payment providers ---

var (
	provMu   sync.RWMutex
	registry *payment.Registry
)

// UseRegistry sets the configured payment providers (the server does it at startup with
// payment.BuildRegistry).
func UseRegistry(r *payment.Registry) {
	provMu.Lock()
	defer provMu.Unlock()
	registry = r
}

// UseProvider adds a provider to the registry (replacing one of the same name) and makes it the default.
// Tests use it; so did startup before several providers could be configured.
func UseProvider(p payment.Provider) {
	provMu.Lock()
	defer provMu.Unlock()
	if registry == nil {
		registry = payment.NewRegistry(p.Name(), p)
		return
	}
	registry = registry.With(p, true)
}

// Registry returns the configured providers, building them from the environment on first use.
func Registry() (*payment.Registry, error) {
	provMu.RLock()
	r := registry
	provMu.RUnlock()
	if r != nil {
		return r, nil
	}
	r, err := payment.BuildRegistry()
	if err != nil {
		return nil, err
	}
	UseRegistry(r)
	return r, nil
}

// ActiveProvider returns the default provider (PAYMENT_PROVIDER, or fake when not live). Checkouts pick
// their provider by the geo rules (ProvidersFor); the default drives the "Test payments" badge of the
// catalog and the development aids.
func ActiveProvider() (payment.Provider, error) {
	r, err := Registry()
	if err != nil {
		return nil, err
	}
	return r.Default()
}

// providerFor returns the provider a subscription or payment was made with, by its stored name. It fails
// clearly when that provider is no longer configured on this server.
func providerFor(name string) (payment.Provider, error) {
	r, err := Registry()
	if err != nil {
		return nil, err
	}
	p, ok := r.Get(name)
	if !ok {
		return nil, fmt.Errorf("%w: this subscription is billed through the payment provider %q, which is not configured on this server (see docs/BILLING.md, \"Payment providers\")", service.ErrConflict, name)
	}
	return p, nil
}

// --- subscriptions and payments ---

// Subscription is an organization's paid plan: the locked price (Quote) until PeriodEnd.
type Subscription struct {
	ID              uuid.UUID  `json:"id"`
	OrgID           uuid.UUID  `json:"orgId"`
	Plan            int        `json:"plan"`
	PlanName        string     `json:"planName"`
	Currency        string     `json:"currency"`
	Period          Period     `json:"period"`
	Status          string     `json:"status"`
	Quote           Quote      `json:"quote"`
	PeriodStart     time.Time  `json:"periodStart"`
	PeriodEnd       time.Time  `json:"periodEnd"`
	PendingPlan     *int       `json:"pendingPlan"`
	PendingPlanName *string    `json:"pendingPlanName"`
	PendingPeriod   *Period    `json:"pendingPeriod"`
	Provider        string     `json:"provider"`
	ProviderRef     *string    `json:"-"`
	CancelAtEnd     bool       `json:"cancelAtEnd"`
	RetryCount      int        `json:"retryCount"`
	NextRetryAt     *time.Time `json:"nextRetryAt"`
	// A fixed term (term.go): the current period is payment PeriodsBilled of TermPeriods; after the last
	// one the subscription ends at TermEndsAt and the organization moves to TermThenPlan (nil = Free).
	PeriodsBilled    int        `json:"periodsBilled"`
	TermPeriods      *int       `json:"termPeriods"`
	TermThenPlan     *int       `json:"termThenPlan"`
	TermThenPlanName *string    `json:"termThenPlanName"`
	TermEndsAt       *time.Time `json:"termEndsAt"`
	// BillingCountry is the country the customer chose at checkout (ISO-3166 alpha-2); it picked the
	// provider. Nil for subscriptions from before it was recorded.
	BillingCountry *string `json:"billingCountry"`
}

// Live reports a subscription that is still billed (active or past due).
func (s *Subscription) Live() bool {
	return s != nil && (s.Status == StatusActive || s.Status == StatusPastDue)
}

const subscriptionCols = `s.id, s.org_id, s.plan, p.name, s.currency, s.period, s.status, s.quote, s.period_start, s.period_end,
	s.pending_plan, pp.name, s.pending_period, s.provider, s.provider_ref, s.cancel_at_end, s.retry_count, s.next_retry_at,
	s.periods_billed, s.term_periods, s.term_then_plan, tp.name, s.billing_country`

const subscriptionFrom = ` FROM subscription s JOIN plan p ON p.plan = s.plan LEFT JOIN plan pp ON pp.plan = s.pending_plan
	LEFT JOIN plan tp ON tp.plan = s.term_then_plan`

func scanSubscription(row pgx.Row) (*Subscription, error) {
	s := &Subscription{}
	var quote []byte
	var pendingPeriod *string
	err := row.Scan(&s.ID, &s.OrgID, &s.Plan, &s.PlanName, &s.Currency, &s.Period, &s.Status, &quote, &s.PeriodStart, &s.PeriodEnd,
		&s.PendingPlan, &s.PendingPlanName, &pendingPeriod, &s.Provider, &s.ProviderRef, &s.CancelAtEnd, &s.RetryCount, &s.NextRetryAt,
		&s.PeriodsBilled, &s.TermPeriods, &s.TermThenPlan, &s.TermThenPlanName, &s.BillingCountry)
	if err != nil {
		return nil, err
	}
	if pendingPeriod != nil {
		p := Period(*pendingPeriod)
		s.PendingPeriod = &p
	}
	if err := json.Unmarshal(quote, &s.Quote); err != nil {
		return nil, fmt.Errorf("failed to read the subscription quote: %w", err)
	}
	s.TermEndsAt = s.termEnd()
	return s, nil
}

func loadSubscription(ctx context.Context, q querier, orgID uuid.UUID, lock bool) (*Subscription, error) {
	sql := "SELECT " + subscriptionCols + subscriptionFrom + " WHERE s.org_id = $1"
	if lock {
		sql += " FOR UPDATE OF s"
	}
	s, err := scanSubscription(q.QueryRow(ctx, sql, orgID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load the subscription: %w", err)
	}
	return s, nil
}

// GetSubscription returns an organization's subscription, or nil when it never had one.
func GetSubscription(ctx context.Context, orgID uuid.UUID) (*Subscription, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return loadSubscription(ctx, conn, orgID, false)
}

// Payment is one charge (or its attempt).
type Payment struct {
	ID           uuid.UUID  `json:"id"`
	OrgID        uuid.UUID  `json:"orgId"`
	Subscription *uuid.UUID `json:"subscription"`
	Kind         string     `json:"kind"`
	AmountMinor  int64      `json:"amountMinor"`
	Currency     string     `json:"currency"`
	Quote        Quote      `json:"quote"`
	Status       string     `json:"status"`
	Provider     string     `json:"provider"`
	Message      *string    `json:"message"`
	CreatedAt    time.Time  `json:"createdAt"`
}

const paymentCols = "id, org_id, subscription, kind, amount_minor, currency, quote, status, provider, message, created_at"

func scanPayment(row pgx.Row) (*Payment, error) {
	p := &Payment{}
	var quote []byte
	if err := row.Scan(&p.ID, &p.OrgID, &p.Subscription, &p.Kind, &p.AmountMinor, &p.Currency, &quote, &p.Status, &p.Provider, &p.Message, &p.CreatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(quote, &p.Quote); err != nil {
		return nil, fmt.Errorf("failed to read the payment quote: %w", err)
	}
	return p, nil
}

// GetPayment loads one payment.
func GetPayment(ctx context.Context, id uuid.UUID) (*Payment, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	p, err := scanPayment(conn.QueryRow(ctx, "SELECT "+paymentCols+" FROM payment WHERE id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: payment %v", service.ErrNotFound, id)
	}
	return p, err
}

// ListPayments returns an organization's payments, newest first.
func ListPayments(ctx context.Context, orgID uuid.UUID) ([]Payment, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+paymentCols+" FROM payment WHERE org_id = $1 ORDER BY created_at DESC LIMIT 200", orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list payments: %w", err)
	}
	defer rows.Close()
	out := []Payment{}
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func insertPayment(ctx context.Context, q querier, orgID uuid.UUID, sub *uuid.UUID, kind string, quote Quote, amount int64, prov string, key *string, by *uuid.UUID) (uuid.UUID, error) {
	id, err := uuid.NewV4()
	if err != nil {
		return uuid.Nil, err
	}
	raw, err := json.Marshal(quote)
	if err != nil {
		return uuid.Nil, err
	}
	if _, err := q.Exec(ctx, `INSERT INTO payment (id, org_id, subscription, kind, amount_minor, currency, quote, status, provider, idempotency_key, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending', $8, $9, $10)`,
		id, orgID, sub, kind, amount, quote.Currency, raw, prov, key, by); err != nil {
		return uuid.Nil, fmt.Errorf("failed to record the payment: %w", err)
	}
	return id, nil
}

func finishPayment(ctx context.Context, q querier, id uuid.UUID, status, providerRef, message string) error {
	_, err := q.Exec(ctx, "UPDATE payment SET status = $2, provider_ref = COALESCE(NULLIF($3, ''), provider_ref), message = NULLIF($4, '') WHERE id = $1",
		id, status, providerRef, message)
	if err != nil {
		return fmt.Errorf("failed to update the payment: %w", err)
	}
	return nil
}

// --- quotes and plan changes ---

// discountsFor returns the organization's running personal price and promo code. Phase 4 fills it in;
// until then there are none.
func discountsFor(context.Context, *uuid.UUID, int, Period) (*Adjustment, *Promo, error) {
	return nil, nil, nil
}

// quoteIn prices a plan for an organization (nil = no organization yet) inside q.
func quoteIn(ctx context.Context, q querier, orgID *uuid.UUID, plan int, currency string, period Period, now time.Time) (Quote, error) {
	if !period.Valid() {
		return Quote{}, fmt.Errorf("%w: period must be month or year", service.ErrValidation)
	}
	code, ok := payment.NormalizeCurrency(currency)
	if !ok {
		return Quote{}, fmt.Errorf("%w: %q is not a currency code", service.ErrValidation, currency)
	}
	name, pricing, price, err := planPriceFor(ctx, q, plan, code)
	if err != nil {
		return Quote{}, err
	}
	adj, promo, err := discountsFor(ctx, orgID, plan, period)
	if err != nil {
		return Quote{}, err
	}
	s := GetSettings(ctx)
	return Calculate(PriceInput{
		Plan: plan, PlanName: name, Pricing: pricing, Currency: code, Period: period,
		MonthlyMinor: price.MonthlyMinor, AnnualMinor: price.AnnualMinor, AnnualDiscountPercent: s.AnnualDiscountPercent,
		Adjustment: adj, Promo: promo, MaxCombinedDiscount: s.MaxCombinedDiscount, Now: now.UTC(),
	}), nil
}

// Change describes what choosing a plan does to an organization's current subscription.
type Change struct {
	Kind        string `json:"kind"`        // new | upgrade | downgrade | resume | same
	Effective   string `json:"effective"`   // now | period_end
	ChargeMinor int64  `json:"chargeMinor"` // charged now
	CreditMinor int64  `json:"creditMinor"` // the unused part of the current period, deducted from the charge
}

// Change kinds.
const (
	ChangeNew       = "new"
	ChangeUpgrade   = "upgrade"
	ChangeDowngrade = "downgrade"
	ChangeResume    = "resume" // choosing the current plan again clears a scheduled change or cancellation
	ChangeSame      = "same"
)

// Preview is a quote plus what it would change.
type Preview struct {
	Quote        Quote         `json:"quote"`
	Change       Change        `json:"change"`
	Subscription *Subscription `json:"subscription"`
}

// remainingDays returns the whole days left in the period (rounded up) and the period's length in days.
func remainingDays(start, end, now time.Time) (remaining, total int64) {
	total = int64((end.Sub(start) + 12*time.Hour) / (24 * time.Hour))
	if total < 1 {
		total = 1
	}
	left := end.Sub(now)
	if left <= 0 {
		return 0, total
	}
	remaining = int64((left + 24*time.Hour - 1) / (24 * time.Hour))
	return min(remaining, total), total
}

// classify decides what choosing q means for an organization on orgPlan with subscription sub.
func classify(sub *Subscription, orgPlan int, q Quote, now time.Time) (Change, error) {
	if !sub.Live() {
		if q.Plan == orgPlan && q.AmountMinor == 0 {
			return Change{Kind: ChangeSame, Effective: "now"}, nil
		}
		return Change{Kind: ChangeNew, Effective: "now", ChargeMinor: q.AmountMinor}, nil
	}
	if q.Currency != sub.Currency {
		return Change{}, fmt.Errorf("%w: this organization is billed in %s; contact support to change the currency", service.ErrValidation, sub.Currency)
	}
	if q.Plan == sub.Plan && q.Period == sub.Period {
		if sub.PendingPlan != nil || sub.PendingPeriod != nil || sub.CancelAtEnd {
			return Change{Kind: ChangeResume, Effective: "now"}, nil
		}
		return Change{Kind: ChangeSame, Effective: "now"}, nil
	}
	if sub.Status == StatusPastDue {
		return Change{}, fmt.Errorf("%w: the last payment failed; the plan can be changed once it is settled (or cancel the subscription)", service.ErrConflict)
	}
	if sub.TermPeriods != nil && q.Period != sub.Period {
		return Change{}, fmt.Errorf("%w: this subscription has a fixed term, billed %sly; the billing period can't change during the term (contact support)", service.ErrConflict, sub.Period)
	}
	remaining, total := remainingDays(sub.PeriodStart, sub.PeriodEnd, now)
	old := sub.Quote.AmountMinor
	switch {
	case sub.Period == Month && q.Period == Year:
		// a new year starts now; the unused part of the month is credited
		credit := payment.MulDiv(old, remaining, total)
		return Change{Kind: ChangeUpgrade, Effective: "now", ChargeMinor: max(q.AmountMinor-credit, 0), CreditMinor: credit}, nil
	case sub.Period == Year && q.Period == Month:
		return Change{Kind: ChangeDowngrade, Effective: "period_end"}, nil
	case q.AmountMinor > old:
		// same period, costs more: pay the difference for the rest of the period
		return Change{Kind: ChangeUpgrade, Effective: "now", ChargeMinor: payment.MulDiv(q.AmountMinor-old, remaining, total)}, nil
	default:
		return Change{Kind: ChangeDowngrade, Effective: "period_end"}, nil
	}
}

func orgPlan(ctx context.Context, q querier, orgID uuid.UUID) (int, error) {
	var plan int
	err := q.QueryRow(ctx, "SELECT plan FROM organization WHERE id = $1", orgID).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
	}
	return plan, err
}

// checkCurrency accepts an offered currency, or the currency an organization is already billed in.
func checkCurrency(ctx context.Context, currency string, sub *Subscription) error {
	code, _ := payment.NormalizeCurrency(currency)
	if sub != nil && sub.Currency == code {
		return nil
	}
	offered, err := OfferedCurrencies(ctx)
	if err != nil {
		return err
	}
	for _, c := range offered {
		if c == code {
			return nil
		}
	}
	return fmt.Errorf("%w: %s is not offered", service.ErrValidation, currency)
}

// PreviewChange quotes a plan for an organization (nil = not signed in / no organization) and says
// what choosing it would do.
func PreviewChange(ctx context.Context, orgID *uuid.UUID, plan int, currency string, period Period, now time.Time) (Preview, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Preview{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var sub *Subscription
	current := FreePlan
	if orgID != nil {
		if sub, err = loadSubscription(ctx, conn, *orgID, false); err != nil {
			return Preview{}, err
		}
		if current, err = orgPlan(ctx, conn, *orgID); err != nil {
			return Preview{}, err
		}
	}
	if err := checkVisible(ctx, conn, orgID, plan, current, sub); err != nil {
		return Preview{}, err
	}
	if err := checkCurrency(ctx, currency, sub); err != nil {
		return Preview{}, err
	}
	q, err := quoteIn(ctx, conn, orgID, plan, currency, period, now)
	if err != nil {
		return Preview{}, err
	}
	ch, err := classify(sub, current, q, now)
	if err != nil {
		return Preview{}, err
	}
	if !sub.Live() {
		sub = nil
	}
	return Preview{Quote: q, Change: ch, Subscription: sub}, nil
}

// CheckoutInput is a customer's choice of plan.
type CheckoutInput struct {
	OrgID      uuid.UUID
	Plan       int
	Currency   string
	Period     Period
	Email      string
	Country    string // the organization's expected country (a hint), when BillingCountry is empty
	SuccessURL string
	CancelURL  string
	By         uuid.UUID
	// BillingCountry is the country the customer is billed in (ISO-3166 alpha-2); the geo rules offer
	// providers for it. Provider is the one the customer chose among them ("" = the first offered).
	BillingCountry string
	Provider       string
	// AppBaseURL is the web app's origin, for a provider whose checkout runs on a lnk.by page.
	AppBaseURL string
	// APIBaseURL is the API's public origin: the provider's webhook is APIBaseURL/billing/webhook/<name>.
	APIBaseURL string
	// Language is the customer's UI language, for the provider's page.
	Language string
}

// CheckoutResult tells the web app what happened.
type CheckoutResult struct {
	Status    string     `json:"status"` // redirect | applied | scheduled | pending
	URL       string     `json:"url,omitempty"`
	PaymentID *uuid.UUID `json:"paymentId,omitempty"`
	Message   string     `json:"message,omitempty"`
	Change    Change     `json:"change"`
	Quote     Quote      `json:"quote"`
}

// Checkout carries out a plan choice: a first paid plan goes to the provider's checkout page; an upgrade
// charges the saved payment method for the prorated difference; a downgrade (and annual → monthly) is
// scheduled for the end of the period; anything costing 0 now applies at once.
func Checkout(ctx context.Context, in CheckoutInput, now time.Time) (CheckoutResult, error) {
	defer orgchange.Changed(in.OrgID) // re-check the alerts (docs/INBOX.md); harmless when nothing changed
	pv, err := PreviewChange(ctx, &in.OrgID, in.Plan, in.Currency, in.Period, now)
	if err != nil {
		return CheckoutResult{}, err
	}
	res := CheckoutResult{Change: pv.Change, Quote: pv.Quote}
	sub := pv.Subscription
	by := &in.By
	if in.By == uuid.Nil {
		by = nil
	}

	switch pv.Change.Kind {
	case ChangeSame:
		return CheckoutResult{}, fmt.Errorf("%w: the organization is already on this plan", service.ErrConflict)

	case ChangeResume:
		err := withTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE subscription SET pending_plan = NULL, pending_period = NULL, cancel_at_end = false WHERE id = $1", sub.ID)
			return err
		})
		res.Status = "applied"
		return res, err

	case ChangeDowngrade:
		err := withTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "UPDATE subscription SET pending_plan = $2, pending_period = $3, cancel_at_end = false WHERE id = $1",
				sub.ID, in.Plan, string(in.Period))
			return err
		})
		res.Status = "scheduled"
		return res, err

	case ChangeNew:
		if pv.Change.ChargeMinor == 0 {
			// a free plan (or one fully discounted): no payment, no subscription
			err := withTx(ctx, func(tx pgx.Tx) error { return setPlan(ctx, tx, in.OrgID, in.Plan, "", "free plan chosen") })
			res.Status = "applied"
			return res, err
		}
		country := in.BillingCountry
		if country == "" {
			country = in.Country
		}
		// no country at all (an API client): the default provider list, and no billing country stored
		var storedCountry *string
		if strings.TrimSpace(country) != "" {
			c, ok := payment.NormalizeCountry(country)
			if !ok {
				return CheckoutResult{}, fmt.Errorf("%w: %q is not a country code (ISO-3166 alpha-2, e.g. IL)", service.ErrValidation, country)
			}
			country, storedCountry = c, &c
		}
		prov, err := checkoutProvider(ctx, country, in.Provider)
		if err != nil {
			return CheckoutResult{}, err
		}
		var pid uuid.UUID
		if err := withTx(ctx, func(tx pgx.Tx) error {
			if pid, err = insertPayment(ctx, tx, in.OrgID, nil, KindInitial, pv.Quote, pv.Quote.AmountMinor, prov.Name(), nil, by); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "UPDATE payment SET billing_country = $2 WHERE id = $1", pid, storedCountry)
			return err
		}); err != nil {
			return CheckoutResult{}, err
		}
		co, err := prov.StartCheckout(ctx, payment.CheckoutRequest{
			PaymentID: pid, OrgID: in.OrgID, Amount: pv.Quote.Money(), Description: describe(pv.Quote),
			Email: in.Email, Country: country, SuccessURL: in.SuccessURL, CancelURL: in.CancelURL,
			AppBaseURL: in.AppBaseURL, Period: string(pv.Quote.Period), Language: in.Language,
			WebhookURL: webhookURL(in.APIBaseURL, prov.Name()),
		})
		if err != nil {
			_ = withTx(ctx, func(tx pgx.Tx) error { return finishPayment(ctx, tx, pid, "failed", "", err.Error()) })
			return CheckoutResult{}, fmt.Errorf("failed to start checkout: %w", err)
		}
		res.PaymentID, res.URL, res.Message = &pid, co.URL, co.Message
		res.Status = "redirect"
		if co.URL == "" {
			res.Status = "pending"
		}
		return res, nil

	case ChangeUpgrade:
		if pv.Change.ChargeMinor == 0 {
			err := withTx(ctx, func(tx pgx.Tx) error { return applyUpgrade(ctx, tx, sub.ID, pv.Quote, nil, now) })
			res.Status = "applied"
			return res, err
		}
		prov, err := providerFor(sub.Provider)
		if err != nil {
			return CheckoutResult{}, err
		}
		var pid uuid.UUID
		if err := withTx(ctx, func(tx pgx.Tx) error {
			pid, err = insertPayment(ctx, tx, in.OrgID, &sub.ID, KindProration, pv.Quote, pv.Change.ChargeMinor, prov.Name(), nil, by)
			return err
		}); err != nil {
			return CheckoutResult{}, err
		}
		ref := ""
		if sub.ProviderRef != nil {
			ref = *sub.ProviderRef
		}
		r, err := prov.Charge(ctx, payment.ChargeRequest{
			PaymentID: pid, OrgID: in.OrgID, ProviderRef: ref, Description: describe(pv.Quote) + " (prorated)",
			Amount: payment.Money{AmountMinor: pv.Change.ChargeMinor, Currency: pv.Quote.Currency}, IdempotencyKey: pid.String(),
		})
		if err != nil {
			_ = withTx(ctx, func(tx pgx.Tx) error { return finishPayment(ctx, tx, pid, "failed", "", err.Error()) })
			return CheckoutResult{}, fmt.Errorf("failed to charge: %w", err)
		}
		res.PaymentID = &pid
		switch r.Status {
		case payment.StatusSucceeded:
			err := HandleEvent(ctx, payment.Event{Type: payment.PaymentSucceeded, PaymentID: pid, ProviderRef: r.ProviderRef}, now)
			res.Status = "applied"
			return res, err
		case payment.StatusPending:
			res.Status, res.Message = "pending", r.Message
			return res, nil
		default:
			_ = HandleEvent(ctx, payment.Event{Type: payment.PaymentFailed, PaymentID: pid, ProviderRef: r.ProviderRef, Message: r.Message}, now)
			return CheckoutResult{}, fmt.Errorf("%w: %s", ErrPaymentFailed, r.Message)
		}
	}
	return CheckoutResult{}, fmt.Errorf("unexpected plan change %q", pv.Change.Kind)
}

// webhookURL is a provider's webhook address on the API ("" when the API's address is unknown).
func webhookURL(apiBase, provider string) string {
	if apiBase == "" {
		return ""
	}
	return strings.TrimRight(apiBase, "/") + "/billing/webhook/" + provider
}

func describe(q Quote) string {
	if q.Period == Year {
		return q.PlanName + ", yearly"
	}
	return q.PlanName + ", monthly"
}

func withTx(ctx context.Context, f func(tx pgx.Tx) error) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// applyUpgrade moves a subscription to the plan and period of q now and locks q. A change of period
// (monthly → annual) starts a new period today.
func applyUpgrade(ctx context.Context, tx pgx.Tx, subID uuid.UUID, q Quote, pid *uuid.UUID, now time.Time) error {
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	var orgID uuid.UUID
	if err := tx.QueryRow(ctx, `UPDATE subscription SET plan = $2, period = $3::varchar, quote = $4,
			period_start = CASE WHEN period = $3::varchar THEN period_start ELSE $5 END,
			period_end   = CASE WHEN period = $3::varchar THEN period_end   ELSE $6 END,
			pending_plan = NULL, pending_period = NULL, cancel_at_end = false
		WHERE id = $1 RETURNING org_id`,
		subID, q.Plan, string(q.Period), raw, now, q.Period.AddTo(now)).Scan(&orgID); err != nil {
		return fmt.Errorf("failed to upgrade the subscription: %w", err)
	}
	if err := setPlan(ctx, tx, orgID, q.Plan, "billing", "upgrade paid"); err != nil {
		return err
	}
	return referralPaid(ctx, tx, orgID, pid, q, now)
}

// referralPaid tells the Referral bonus that an organization's subscription is (re)priced by a succeeded
// payment: the bonus follows what the invitee pays (docs/REFERRALS.md).
func referralPaid(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, pid *uuid.UUID, q Quote, now time.Time) error {
	return referral.OnPaidTx(ctx, tx, referral.Paid{OrgID: orgID, PaymentID: pid, AmountMinor: q.AmountMinor, Currency: q.Currency, Yearly: q.Period == Year}, now)
}

// HandleEvent applies a provider's report about one of our payments. It is idempotent: a payment that
// is no longer pending is left alone.
func HandleEvent(ctx context.Context, ev payment.Event, now time.Time) error {
	defer referral.FlushNotices(ctx)
	var org uuid.UUID
	changed := false
	defer func() { orgchange.Changed(org) }() // after the commit: re-check the alerts (docs/INBOX.md)
	paymentRef := ev.PaymentRef
	if paymentRef == "" {
		paymentRef = ev.ProviderRef
	}
	err := withTx(ctx, func(tx pgx.Tx) error {
		p, err := scanPayment(tx.QueryRow(ctx, "SELECT "+paymentCols+" FROM payment WHERE id = $1 FOR UPDATE", ev.PaymentID))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: payment %v", service.ErrNotFound, ev.PaymentID)
		}
		if err != nil {
			return err
		}
		org = p.OrgID
		if ev.Type == payment.RefundFailed {
			return refundFailed(ctx, tx, p, ev, now)
		}
		if expiredCheckout(p) && (ev.Type == payment.CheckoutSucceeded || ev.Type == payment.PaymentSucceeded) {
			// paid after the checkout expired: finalized and flagged for a refund, nothing applied
			return paidAfterEnd(ctx, tx, p, nil, paymentRef)
		}
		if p.Status != "pending" {
			return nil
		}
		changed = true
		// a renewal or upgrade whose subscription has ended (fixed term, cancellation, refund-and-cancel,
		// last failed retry) or has moved on to another period since the charge started: the payment is
		// finalized as reported, but the subscription is left alone
		sub, stale, err := subscriptionFor(ctx, tx, p)
		if err != nil {
			return err
		}
		switch ev.Type {
		case payment.CheckoutSucceeded, payment.PaymentSucceeded:
			if stale {
				return paidAfterEnd(ctx, tx, p, sub, paymentRef)
			}
			if err := finishPayment(ctx, tx, p.ID, "succeeded", paymentRef, ""); err != nil {
				return err
			}
			return paid(ctx, tx, p, sub, ev, now)
		case payment.CheckoutFailed, payment.PaymentFailed:
			if err := finishPayment(ctx, tx, p.ID, "failed", paymentRef, ev.Message); err != nil {
				return err
			}
			if p.Kind == KindRenewal && sub != nil && !stale {
				return renewalFailed(ctx, tx, sub, now)
			}
			return nil
		case payment.RefundSucceeded:
			return nil
		}
		return fmt.Errorf("%w: unknown payment event %q", service.ErrValidation, ev.Type)
	})
	if err == nil && changed {
		syncProviderSchedule(ctx, org) // started, renewed, upgraded or ended: tell a provider with its own schedule
	}
	return err
}

// PaidAfterEndMessage is the note on a payment that succeeded after its subscription had ended (or had
// moved on to another period): the money was taken but nothing was applied, so it should be refunded.
const PaidAfterEndMessage = "Paid after the subscription ended; nothing was applied. Refund this payment."

// subscriptionFor loads and locks the subscription a renewal or upgrade payment belongs to (nil for other
// kinds). stale reports one the payment can no longer apply to: the subscription is gone or no longer
// active/past due, or (a renewal) its renewal date is no longer the one the payment was charged for — the
// subscription was renewed by another payment, or ended and was started again by a new checkout.
func subscriptionFor(ctx context.Context, tx pgx.Tx, p *Payment) (*Subscription, bool, error) {
	if p.Kind != KindRenewal && p.Kind != KindProration {
		return nil, false, nil
	}
	if p.Subscription == nil {
		return nil, false, fmt.Errorf("%s payment %v has no subscription", p.Kind, p.ID)
	}
	sub, err := loadSubscriptionByID(ctx, tx, *p.Subscription)
	if err != nil {
		return nil, false, err
	}
	if !sub.Live() {
		return sub, true, nil
	}
	if p.Kind == KindRenewal {
		var key *string
		if err := tx.QueryRow(ctx, "SELECT idempotency_key FROM payment WHERE id = $1", p.ID).Scan(&key); err != nil {
			return nil, false, fmt.Errorf("failed to read the payment key: %w", err)
		}
		if key != nil {
			if end, ok := renewalKeyPeriodEnd(*key); ok && end != sub.PeriodEnd.Unix() {
				return sub, true, nil
			}
		}
	}
	return sub, false, nil
}

// renewalKey is a renewal charge's idempotency key: the subscription, the renewal date it pays for and
// the attempt.
func renewalKey(sub *Subscription) string {
	return fmt.Sprintf("%s:%d:%d", sub.ID, sub.PeriodEnd.Unix(), sub.RetryCount)
}

// renewalKeyPeriodEnd reads the renewal date (Unix seconds) back from a renewalKey.
func renewalKeyPeriodEnd(key string) (int64, bool) {
	parts := strings.Split(key, ":")
	if len(parts) != 3 {
		return 0, false
	}
	n, err := strconv.ParseInt(parts[1], 10, 64)
	return n, err == nil
}

// paidAfterEnd records a payment that succeeded when its subscription could no longer use it: the payment
// is succeeded (the money was taken), carries PaidAfterEndMessage for the Payments screen, and is audited
// as billing.payment_after_end. The subscription and the organization's plan are not touched. It is not
// refunded automatically: a superadmin refunds it with the Payments screen's Refund… action (see
// docs/BILLING.md, "Late payment results").
func paidAfterEnd(ctx context.Context, tx pgx.Tx, p *Payment, sub *Subscription, providerRef string) error {
	if err := finishPayment(ctx, tx, p.ID, "succeeded", providerRef, PaidAfterEndMessage); err != nil {
		return err
	}
	f := map[string]any{"kind": p.Kind, "amountMinor": p.AmountMinor, "currency": p.Currency, "subscriptionStatus": nil}
	if sub != nil {
		f["subscription"] = sub.ID.String()
		f["subscriptionStatus"] = sub.Status
	}
	slog.Warn("billing: a payment succeeded after its subscription ended; refund it", "payment", p.ID, "org", p.OrgID)
	return audit.Record(ctx, tx, audit.Entry{
		Action: "billing.payment_after_end", OrgID: &p.OrgID, ObjectType: "payment", ObjectID: p.ID.String(),
		Actor: &audit.Actor{Kind: audit.ActorSystem, System: "billing"}, Result: audit.ResultFailure,
		Changes: audit.Fields(f),
	})
}

// paid applies a succeeded payment. sub is the payment's live subscription (renewal and upgrade).
func paid(ctx context.Context, tx pgx.Tx, p *Payment, sub *Subscription, ev payment.Event, now time.Time) error {
	switch p.Kind {
	case KindInitial:
		// the first payment: a new subscription (replacing an ended one) whose period starts now
		raw, err := json.Marshal(p.Quote)
		if err != nil {
			return err
		}
		id, err := uuid.NewV4()
		if err != nil {
			return err
		}
		var subID uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO subscription (id, org_id, plan, currency, period, status, quote, period_start, period_end, provider, provider_ref, billing_country)
			VALUES ($1, $2, $3, $4, $5, 'active', $6, $7, $8, $9, NULLIF($10, ''), (SELECT billing_country FROM payment WHERE id = $11))
			ON CONFLICT (org_id) DO UPDATE SET plan = EXCLUDED.plan, currency = EXCLUDED.currency, period = EXCLUDED.period,
				status = 'active', quote = EXCLUDED.quote, period_start = EXCLUDED.period_start, period_end = EXCLUDED.period_end,
				provider = EXCLUDED.provider, provider_ref = EXCLUDED.provider_ref, pending_plan = NULL, pending_period = NULL,
				cancel_at_end = false, retry_count = 0, next_retry_at = NULL, trial_plan = NULL, trial_end = NULL,
				periods_billed = 1, term_periods = NULL, term_then_plan = NULL, billing_country = EXCLUDED.billing_country
			RETURNING id`,
			id, p.OrgID, p.Quote.Plan, p.Quote.Currency, string(p.Quote.Period), raw, now, p.Quote.Period.AddTo(now), p.Provider, ev.ProviderRef, p.ID).Scan(&subID); err != nil {
			return fmt.Errorf("failed to start the subscription: %w", err)
		}
		if _, err := tx.Exec(ctx, "UPDATE payment SET subscription = $2 WHERE id = $1", p.ID, subID); err != nil {
			return err
		}
		if err := setPlan(ctx, tx, p.OrgID, p.Quote.Plan, "billing", "payment succeeded"); err != nil {
			return err
		}
		return referralPaid(ctx, tx, p.OrgID, &p.ID, p.Quote, now)
	case KindProration:
		return applyUpgrade(ctx, tx, sub.ID, p.Quote, &p.ID, now)
	case KindRenewal:
		return renewed(ctx, tx, sub, p.Quote, &p.ID, now)
	}
	return nil
}

func loadSubscriptionByID(ctx context.Context, q querier, id uuid.UUID) (*Subscription, error) {
	s, err := scanSubscription(q.QueryRow(ctx, "SELECT "+subscriptionCols+subscriptionFrom+" WHERE s.id = $1 FOR UPDATE OF s", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

// Cancel stops renewal: the organization keeps its plan until the end of the period, then moves to Free.
func Cancel(ctx context.Context, orgID uuid.UUID) (*Subscription, error) {
	defer orgchange.Changed(orgID)
	err := withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE subscription SET cancel_at_end = true, pending_plan = NULL, pending_period = NULL WHERE org_id = $1 AND status IN ('active', 'past_due')", orgID)
		if err != nil {
			return fmt.Errorf("failed to cancel: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the organization has no paid subscription", service.ErrNotFound)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetSubscription(ctx, orgID)
}

// Resume undoes Cancel and any scheduled plan change.
func Resume(ctx context.Context, orgID uuid.UUID) (*Subscription, error) {
	defer orgchange.Changed(orgID)
	err := withTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE subscription SET cancel_at_end = false, pending_plan = NULL, pending_period = NULL WHERE org_id = $1 AND status IN ('active', 'past_due')", orgID)
		if err != nil {
			return fmt.Errorf("failed to resume: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the organization has no paid subscription", service.ErrNotFound)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetSubscription(ctx, orgID)
}

// setPlan moves an organization to plan inside tx and records plan.changed in the same transaction. A
// non-empty component attributes the change to the system (a payment event or the renewal loop) rather
// than to whoever is signed in.
func setPlan(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, plan int, component, reason string) error {
	var from int
	if err := tx.QueryRow(ctx, "SELECT plan FROM organization WHERE id = $1", orgID).Scan(&from); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := entitlement.SetOrgPlanTx(ctx, tx, orgID, plan); err != nil {
		return err
	}
	if from == plan {
		return nil
	}
	e := audit.Entry{
		Action: "plan.changed", OrgID: &orgID, ObjectType: "organization", ObjectID: orgID.String(),
		Changes: map[string]audit.Change{"plan": {Before: from, After: plan}, "reason": {After: reason}},
	}
	if component != "" {
		e.Actor = &audit.Actor{Kind: audit.ActorSystem, System: component}
	}
	return audit.Record(ctx, tx, e)
}
