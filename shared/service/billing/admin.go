package billing

// The billing manager (docs/BILLING.md, "Billing manager (superadmin)"): every payment across
// organizations, filtered, sorted and paged on the server, with a per-currency summary and a CSV stream.
// Callers gate it to superadmins.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
)

// PaymentFilter narrows the payment list. Empty fields don't filter.
type PaymentFilter struct {
	From, To  *time.Time // created_at in [From, To)
	OrgID     *uuid.UUID // one organization
	Org       string     // organization name contains (case-insensitive)
	User      string     // payer's email or name contains (case-insensitive)
	Status    string     // pending | succeeded | failed
	Kind      string     // initial | renewal | proration | refund
	Provider  string
	Currency  string
	Plan      *int       // the plan the payment bought (from its quote)
	MinAmount *int64     // amount_minor >= MinAmount
	MaxAmount *int64     // amount_minor <= MaxAmount
	RefundOf  *uuid.UUID // the refunds of one payment
}

// PaymentSort orders the list by date (created_at, the default) or amount; newest/largest first unless
// Asc.
type PaymentSort struct {
	Column string // date | amount
	Asc    bool
}

// AdminPayment is one row of the billing manager.
type AdminPayment struct {
	ID           uuid.UUID    `json:"id"`
	CreatedAt    time.Time    `json:"createdAt"`
	AmountMinor  int64        `json:"amountMinor"`
	Currency     string       `json:"currency"`
	Amount       string       `json:"amount"`      // AmountMinor in major units, e.g. "9.00"
	MinorDigits  int          `json:"minorDigits"` // decimals of Currency's minor unit (payment.MinorDigits)
	Kind         string       `json:"kind"`
	Status       string       `json:"status"`
	Message      *string      `json:"message"`
	Plan         int          `json:"plan"`
	PlanName     string       `json:"planName"`
	Period       Period       `json:"period"`
	Quote        Quote        `json:"quote"`
	Provider     string       `json:"provider"`
	ProviderRef  *string      `json:"providerRef"`
	Subscription *uuid.UUID   `json:"subscription"`
	Org          PaymentOrg   `json:"org"`
	User         *PaymentUser `json:"user"` // nil: a renewal (no one paid by hand) or a deleted account
	// Refunds (docs/BILLING.md, "Refunds"). A refund row has RefundOf (the payment refunded) and Reason;
	// a refundable payment has RefundedMinor (succeeded refunds, positive) and RefundableMinor (what is
	// left: the amount less succeeded and pending refunds; 0 for anything that can't be refunded).
	RefundOf        *uuid.UUID `json:"refundOf"`
	Reason          *string    `json:"reason"`
	RefundedMinor   int64      `json:"refundedMinor"`
	RefundableMinor int64      `json:"refundableMinor"`
}

// PaymentOrg / PaymentUser name the organization billed and the user who paid.
type PaymentOrg struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type PaymentUser struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

// CurrencyTotal sums the succeeded payments of one currency (refunds are negative amounts).
type CurrencyTotal struct {
	Currency string `json:"currency"`
	Count    int    `json:"count"`
	SumMinor int64  `json:"sumMinor"`
	Sum      string `json:"sum"`
}

// PaymentPage is one page of the list, the total matching it, and the summary of the whole filtered set.
type PaymentPage struct {
	Payments []AdminPayment  `json:"payments"`
	Total    int             `json:"total"`
	Limit    int             `json:"limit"`
	Offset   int             `json:"offset"`
	Summary  []CurrencyTotal `json:"summary"`
}

// MaxPaymentPage bounds a page.
const MaxPaymentPage = 200

var (
	paymentStatuses = []string{"pending", "succeeded", "failed"}
	paymentKinds    = []string{KindInitial, KindRenewal, KindProration, KindRefund}
)

func oneOf(field, v string, allowed []string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return fmt.Errorf("%w: %s must be one of %s", service.ErrValidation, field, strings.Join(allowed, ", "))
}

// likePattern escapes LIKE wildcards in s and wraps it in %…%.
func likePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(s) + "%"
}

// where builds the WHERE clause (with a leading " WHERE " when not empty) and its arguments.
func (f PaymentFilter) where() (string, []any, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.From != nil {
		add("p.created_at >= ?", *f.From)
	}
	if f.To != nil {
		add("p.created_at < ?", *f.To)
	}
	if f.OrgID != nil {
		add("p.org_id = ?", *f.OrgID)
	}
	if s := strings.TrimSpace(f.Org); s != "" {
		add(`o.name ILIKE ?`, likePattern(s))
	}
	if s := strings.TrimSpace(f.User); s != "" {
		add(`(c.email ILIKE ? OR c.name ILIKE ?)`, likePattern(s)) // both ? are the same argument
	}
	if f.Status != "" {
		if err := oneOf("status", f.Status, paymentStatuses); err != nil {
			return "", nil, err
		}
		add("p.status = ?", f.Status)
	}
	if f.Kind != "" {
		if err := oneOf("kind", f.Kind, paymentKinds); err != nil {
			return "", nil, err
		}
		add("p.kind = ?", f.Kind)
	}
	if f.Provider != "" {
		add("p.provider = ?", f.Provider)
	}
	if f.Currency != "" {
		cur, ok := payment.NormalizeCurrency(f.Currency)
		if !ok {
			return "", nil, fmt.Errorf("%w: currency must be a 3-letter code", service.ErrValidation)
		}
		add("p.currency = ?", cur)
	}
	if f.Plan != nil {
		add("(p.quote->>'plan')::int = ?", *f.Plan)
	}
	if f.MinAmount != nil {
		add("p.amount_minor >= ?", *f.MinAmount)
	}
	if f.MaxAmount != nil {
		add("p.amount_minor <= ?", *f.MaxAmount)
	}
	if f.RefundOf != nil {
		add("p.refund_of = ?", *f.RefundOf)
	}
	if len(conds) == 0 {
		return "", nil, nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

const adminPaymentFrom = ` FROM payment p JOIN organization o ON o.id = p.org_id LEFT JOIN customer c ON c.id = p.created_by`

const adminPaymentCols = `p.id, p.created_at, p.amount_minor, p.currency, p.kind, p.status, p.message, p.quote, p.provider,
	p.provider_ref, p.subscription, o.id, o.name, c.id, c.email, c.name, p.refund_of, p.reason,
	COALESCE(rf.done, 0), COALESCE(rf.held, 0)`

// adminPaymentRefunds sums each payment's refunds (refund rows are negative): done = succeeded, held =
// succeeded + pending (what is no longer refundable). It is a lateral join over idx_payment_refund_of.
const adminPaymentRefunds = ` LEFT JOIN LATERAL (SELECT -sum(r.amount_minor) FILTER (WHERE r.status = 'succeeded') AS done,
	-sum(r.amount_minor) FILTER (WHERE r.status IN ('succeeded', 'pending')) AS held
	FROM payment r WHERE r.refund_of = p.id) rf ON true`

func (s PaymentSort) orderBy() (string, error) {
	dir := "DESC"
	if s.Asc {
		dir = "ASC"
	}
	switch s.Column {
	case "", "date":
		return " ORDER BY p.created_at " + dir + ", p.id " + dir, nil
	case "amount":
		return " ORDER BY p.amount_minor " + dir + ", p.created_at DESC, p.id DESC", nil
	}
	return "", fmt.Errorf("%w: sort must be date or amount", service.ErrValidation)
}

func scanAdminPayment(row pgx.Row) (AdminPayment, error) {
	var p AdminPayment
	var quote []byte
	var uid *uuid.UUID
	var email, name *string
	var held int64
	if err := row.Scan(&p.ID, &p.CreatedAt, &p.AmountMinor, &p.Currency, &p.Kind, &p.Status, &p.Message, &quote, &p.Provider,
		&p.ProviderRef, &p.Subscription, &p.Org.ID, &p.Org.Name, &uid, &email, &name, &p.RefundOf, &p.Reason,
		&p.RefundedMinor, &held); err != nil {
		return p, fmt.Errorf("failed to read a payment: %w", err)
	}
	if refundable(p.Kind, p.Status) {
		p.RefundableMinor = max(p.AmountMinor-held, 0)
	}
	if err := json.Unmarshal(quote, &p.Quote); err != nil {
		return p, fmt.Errorf("failed to read the payment quote: %w", err)
	}
	p.Plan, p.PlanName, p.Period = p.Quote.Plan, p.Quote.PlanName, p.Quote.Period
	p.ProviderRef = payment.MaskRefPtr(p.ProviderRef) // may carry a card token (Cardcom, Tranzila)
	p.Amount = payment.Money{AmountMinor: p.AmountMinor, Currency: p.Currency}.Decimal()
	p.MinorDigits = payment.MinorDigits(p.Currency)
	if uid != nil {
		p.User = &PaymentUser{ID: *uid}
		if email != nil {
			p.User.Email = *email
		}
		if name != nil {
			p.User.Name = *name
		}
	}
	return p, nil
}

// QueryPayments returns one page of the filtered payments (limit 1..MaxPaymentPage, default 50), the
// number matching, and the succeeded totals per currency of the whole filtered set.
func QueryPayments(ctx context.Context, f PaymentFilter, s PaymentSort, limit, offset int) (PaymentPage, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, MaxPaymentPage)
	offset = max(offset, 0)
	page := PaymentPage{Payments: []AdminPayment{}, Summary: []CurrencyTotal{}, Limit: limit, Offset: offset}
	where, args, err := f.where()
	if err != nil {
		return page, err
	}
	order, err := s.orderBy()
	if err != nil {
		return page, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return page, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	if err := conn.QueryRow(ctx, "SELECT count(*)"+adminPaymentFrom+where, args...).Scan(&page.Total); err != nil {
		return page, fmt.Errorf("failed to count payments: %w", err)
	}
	n := len(args)
	rows, err := conn.Query(ctx, "SELECT "+adminPaymentCols+adminPaymentFrom+adminPaymentRefunds+where+order+
		fmt.Sprintf(" LIMIT $%d OFFSET $%d", n+1, n+2), append(args, limit, offset)...)
	if err != nil {
		return page, fmt.Errorf("failed to list payments: %w", err)
	}
	for rows.Next() {
		p, err := scanAdminPayment(rows)
		if err != nil {
			rows.Close()
			return page, err
		}
		page.Payments = append(page.Payments, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return page, fmt.Errorf("failed to list payments: %w", err)
	}

	sumWhere := " WHERE p.status = 'succeeded'"
	if where != "" {
		sumWhere = where + " AND p.status = 'succeeded'"
	}
	rows, err = conn.Query(ctx, "SELECT p.currency, count(*), COALESCE(sum(p.amount_minor), 0)"+adminPaymentFrom+sumWhere+
		" GROUP BY p.currency ORDER BY p.currency", args...)
	if err != nil {
		return page, fmt.Errorf("failed to sum payments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t CurrencyTotal
		if err := rows.Scan(&t.Currency, &t.Count, &t.SumMinor); err != nil {
			return page, fmt.Errorf("failed to sum payments: %w", err)
		}
		t.Sum = payment.Money{AmountMinor: t.SumMinor, Currency: t.Currency}.Decimal()
		page.Summary = append(page.Summary, t)
	}
	return page, rows.Err()
}

// ValidatePaymentQuery reports a bad filter or sort before a stream starts writing.
func ValidatePaymentQuery(f PaymentFilter, s PaymentSort) error {
	if _, _, err := f.where(); err != nil {
		return err
	}
	_, err := s.orderBy()
	return err
}

// StreamPayments calls fn for every filtered payment in order (for the CSV export).
func StreamPayments(ctx context.Context, f PaymentFilter, s PaymentSort, fn func(AdminPayment) error) error {
	where, args, err := f.where()
	if err != nil {
		return err
	}
	order, err := s.orderBy()
	if err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+adminPaymentCols+adminPaymentFrom+adminPaymentRefunds+where+order, args...)
	if err != nil {
		return fmt.Errorf("failed to list payments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanAdminPayment(rows)
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
	}
	return rows.Err()
}

// AdminSubscription is an organization's subscription as the billing manager shows it: everything,
// including the provider's customer reference, masked when it may carry a card token (payment.MaskRef).
type AdminSubscription struct {
	*Subscription
	ProviderRef *string `json:"providerRef"`
	Amount      string  `json:"amount"` // the locked price per period in major units
}

// AdminGetSubscription returns an organization's subscription for the billing manager, or nil.
func AdminGetSubscription(ctx context.Context, orgID uuid.UUID) (*AdminSubscription, error) {
	sub, err := GetSubscription(ctx, orgID)
	if err != nil || sub == nil {
		return nil, err
	}
	return &AdminSubscription{Subscription: sub, ProviderRef: payment.MaskRefPtr(sub.ProviderRef), Amount: sub.Quote.Money().Decimal()}, nil
}

// AdminGetPayment returns one payment as the billing manager lists it.
func AdminGetPayment(ctx context.Context, id uuid.UUID) (AdminPayment, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return AdminPayment{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	p, err := scanAdminPayment(conn.QueryRow(ctx, "SELECT "+adminPaymentCols+adminPaymentFrom+adminPaymentRefunds+" WHERE p.id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, fmt.Errorf("%w: payment %v", service.ErrNotFound, id)
	}
	return p, err
}
