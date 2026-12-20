package billing

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/settings"
)

// querier is satisfied by *pgxpool.Conn and pgx.Tx.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// --- settings ---

// Settings are the billing system settings (stored with the other platform settings).
type Settings struct {
	AnnualDiscountPercent int      `json:"annualDiscountPercent"`
	MaxCombinedDiscount   *int     `json:"maxCombinedDiscount"` // nil = no cap
	Currencies            []string `json:"currencies"`          // offered at checkout, when complete
}

// GetSettings reads the billing settings.
func GetSettings(ctx context.Context) Settings {
	s := Settings{AnnualDiscountPercent: 17, Currencies: settings.Currencies(settings.Value(ctx, settings.KeyBillingCurrencies))}
	if n, ok := settings.Int(ctx, settings.KeyAnnualDiscount); ok && n >= 0 && n <= 100 {
		s.AnnualDiscountPercent = n
	}
	if n, ok := settings.Int(ctx, settings.KeyMaxCombinedDiscount); ok && n >= 0 && n <= 100 {
		s.MaxCombinedDiscount = &n
	}
	if len(s.Currencies) == 0 {
		s.Currencies = []string{"USD"}
	}
	return s
}

// SetSettings validates and saves the billing settings. A currency can be offered only when every plan
// has a price in it.
func SetSettings(ctx context.Context, s Settings, by uuid.UUID) (Settings, error) {
	if s.AnnualDiscountPercent < 0 || s.AnnualDiscountPercent > 100 {
		return Settings{}, fmt.Errorf("%w: annualDiscountPercent must be between 0 and 100", service.ErrValidation)
	}
	if s.MaxCombinedDiscount != nil && (*s.MaxCombinedDiscount < 0 || *s.MaxCombinedDiscount > 100) {
		return Settings{}, fmt.Errorf("%w: maxCombinedDiscount must be between 0 and 100", service.ErrValidation)
	}
	codes := []string{}
	for _, c := range s.Currencies {
		code, ok := payment.NormalizeCurrency(c)
		if !ok {
			return Settings{}, fmt.Errorf("%w: %q is not a currency code", service.ErrValidation, c)
		}
		codes = append(codes, code)
	}
	codes = settings.Currencies(strings.Join(codes, ","))
	if len(codes) == 0 {
		return Settings{}, fmt.Errorf("%w: at least one currency is required", service.ErrValidation)
	}
	missing, err := plansWithoutPrice(ctx, codes)
	if err != nil {
		return Settings{}, err
	}
	for _, c := range codes {
		if names := missing[c]; len(names) > 0 {
			return Settings{}, fmt.Errorf("%w: the %s price list is incomplete: no price for %s", service.ErrValidation, c, strings.Join(names, ", "))
		}
	}
	cap := ""
	if s.MaxCombinedDiscount != nil {
		cap = fmt.Sprint(*s.MaxCombinedDiscount)
	}
	for k, v := range map[string]string{
		settings.KeyAnnualDiscount:      fmt.Sprint(s.AnnualDiscountPercent),
		settings.KeyMaxCombinedDiscount: cap,
		settings.KeyBillingCurrencies:   strings.Join(codes, ","),
	} {
		if err := settings.Set(ctx, k, v, by); err != nil {
			return Settings{}, err
		}
	}
	return GetSettings(ctx), nil
}

// plansWithoutPrice maps every currency that appears in any price list, is configured, or is in extra
// to the names of fixed-priced plans for everyone with no price in it. (Composed plans are priced from
// feature prices; a plan for one organization is priced in that organization's currency.)
func plansWithoutPrice(ctx context.Context, extra []string) (map[string][]string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `
		WITH cur AS (SELECT DISTINCT currency FROM plan_price UNION SELECT unnest($1::text[]))
		SELECT cur.currency, p.name FROM cur CROSS JOIN plan p
		 WHERE p.pricing = 'fixed' AND p.audience = 'everyone'
		   AND NOT EXISTS (SELECT 1 FROM plan_price pp WHERE pp.plan = p.plan AND pp.currency = cur.currency)
		 ORDER BY cur.currency, p.plan`, append(GetSettings(ctx).Currencies, extra...))
	if err != nil {
		return nil, fmt.Errorf("failed to check price lists: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var c, name string
		if err := rows.Scan(&c, &name); err != nil {
			return nil, err
		}
		out[c] = append(out[c], name)
	}
	return out, rows.Err()
}

// OfferedCurrencies are the configured currencies whose price list is complete, in configured order.
func OfferedCurrencies(ctx context.Context) ([]string, error) {
	missing, err := plansWithoutPrice(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, c := range GetSettings(ctx).Currencies {
		if len(missing[c]) == 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

// --- plan prices ---

// PlanPrice is one plan's price list entry in one currency.
type PlanPrice struct {
	Plan         int    `json:"plan"`
	Currency     string `json:"currency"`
	MonthlyMinor int64  `json:"monthlyMinor"`
	AnnualMinor  *int64 `json:"annualMinor"` // nil = monthly × 12 less the annual discount
}

// ListPlanPrices returns every plan's prices, by plan then currency.
func ListPlanPrices(ctx context.Context) ([]PlanPrice, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return planPrices(ctx, conn, "")
}

func planPrices(ctx context.Context, q querier, currency string) ([]PlanPrice, error) {
	rows, err := q.Query(ctx, `SELECT plan, currency, monthly_minor, annual_minor FROM plan_price
		WHERE $1 = '' OR currency = $1 ORDER BY plan, currency`, currency)
	if err != nil {
		return nil, fmt.Errorf("failed to list plan prices: %w", err)
	}
	defer rows.Close()
	out := []PlanPrice{}
	for rows.Next() {
		var p PlanPrice
		if err := rows.Scan(&p.Plan, &p.Currency, &p.MonthlyMinor, &p.AnnualMinor); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPlanPrices replaces a plan's price list. The USD price (else the first) is mirrored into the
// deprecated plan.price_cents / plan.currency until they are dropped.
func SetPlanPrices(ctx context.Context, plan int, prices []PlanPrice) ([]PlanPrice, error) {
	seen := map[string]bool{}
	for i := range prices {
		c, ok := payment.NormalizeCurrency(prices[i].Currency)
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: %q is not a currency code", service.ErrValidation, prices[i].Currency)
		case seen[c]:
			return nil, fmt.Errorf("%w: %s is listed twice", service.ErrValidation, c)
		case prices[i].MonthlyMinor < 0 || (prices[i].AnnualMinor != nil && *prices[i].AnnualMinor < 0):
			return nil, fmt.Errorf("%w: prices must be >= 0", service.ErrValidation)
		case prices[i].MonthlyMinor > 1<<31-1 || (prices[i].AnnualMinor != nil && *prices[i].AnnualMinor > 1<<31-1):
			return nil, fmt.Errorf("%w: price is too large", service.ErrValidation)
		}
		seen[c] = true
		prices[i].Currency, prices[i].Plan = c, plan
	}
	if len(prices) == 0 {
		return nil, fmt.Errorf("%w: a plan needs at least one price", service.ErrValidation)
	}
	offered := GetSettings(ctx).Currencies
	for _, c := range offered {
		if !seen[c] {
			return nil, fmt.Errorf("%w: %s is offered at checkout, so every plan needs a price in it", service.ErrValidation, c)
		}
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM plan WHERE plan = $1)", plan).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: plan %d", service.ErrNotFound, plan)
	}
	codes := make([]string, 0, len(prices))
	for _, p := range prices {
		codes = append(codes, p.Currency)
		if _, err := tx.Exec(ctx, `INSERT INTO plan_price (plan, currency, monthly_minor, annual_minor) VALUES ($1, $2, $3, $4)
			ON CONFLICT (plan, currency) DO UPDATE SET monthly_minor = EXCLUDED.monthly_minor, annual_minor = EXCLUDED.annual_minor`,
			plan, p.Currency, p.MonthlyMinor, p.AnnualMinor); err != nil {
			return nil, fmt.Errorf("failed to save plan price: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM plan_price WHERE plan = $1 AND NOT (currency = ANY($2))", plan, codes); err != nil {
		return nil, fmt.Errorf("failed to remove plan prices: %w", err)
	}
	mirror := prices[0]
	for _, p := range prices {
		if p.Currency == "USD" {
			mirror = p
		}
	}
	if _, err := tx.Exec(ctx, "UPDATE plan SET price_cents = $2, currency = $3 WHERE plan = $1", plan, mirror.MonthlyMinor, mirror.Currency); err != nil {
		return nil, fmt.Errorf("failed to mirror the plan price: %w", err)
	}
	out, err := planPrices(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit plan prices: %w", err)
	}
	mine := []PlanPrice{}
	for _, p := range out {
		if p.Plan == plan {
			mine = append(mine, p)
		}
	}
	return mine, nil
}

// --- feature options and prices ---

// FeatureOption is one sellable value of a feature with its monthly price per currency.
type FeatureOption struct {
	Value  string           `json:"value"`
	Label  *string          `json:"label,omitempty"`
	Sort   int              `json:"sort"`
	Prices map[string]int64 `json:"prices"` // currency → monthly price in minor units
}

// FeatureInfo is a composable feature, the free (root) value, and its options.
type FeatureInfo struct {
	Feature   string          `json:"feature"`
	Kind      FeatureKind     `json:"kind"`
	FreeValue string          `json:"freeValue"` // the root value: an empty composition gets this for free
	Options   []FeatureOption `json:"options"`
}

// ListFeatures returns every composable feature with its options (none = not offered in the composer).
func ListFeatures(ctx context.Context) ([]FeatureInfo, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return listFeaturesIn(ctx, conn)
}

func listFeaturesIn(ctx context.Context, q querier) ([]FeatureInfo, error) {
	floor, err := entitlement.ResolveIn(ctx, q, entitlement.EntRoot)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT o.feature, o.value, o.label, o.sort, p.currency, p.amount_minor
		  FROM feature_option o LEFT JOIN feature_price p ON p.feature = o.feature AND p.value = o.value
		 ORDER BY o.feature, o.sort, o.value, p.currency`)
	if err != nil {
		return nil, fmt.Errorf("failed to list feature options: %w", err)
	}
	defer rows.Close()
	byFeature := map[string][]FeatureOption{}
	for rows.Next() {
		var feature, value string
		var label, currency *string
		var sortN int
		var amount *int64
		if err := rows.Scan(&feature, &value, &label, &sortN, &currency, &amount); err != nil {
			return nil, err
		}
		opts := byFeature[feature]
		if n := len(opts); n == 0 || opts[n-1].Value != value {
			opts = append(opts, FeatureOption{Value: value, Label: label, Sort: sortN, Prices: map[string]int64{}})
		}
		if currency != nil && amount != nil {
			opts[len(opts)-1].Prices[*currency] = *amount
		}
		byFeature[feature] = opts
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]FeatureInfo, 0, len(Features))
	for _, f := range Features {
		opts := byFeature[f.Key]
		if opts == nil {
			opts = []FeatureOption{}
		}
		out = append(out, FeatureInfo{Feature: f.Key, Kind: f.Kind, FreeValue: f.ValueOf(floor), Options: opts})
	}
	return out, nil
}

// SetFeatureOptions replaces a feature's options and prices. An empty list takes the feature out of
// the composer. Otherwise one option must be the free root value, priced 0 in every currency.
func SetFeatureOptions(ctx context.Context, feature string, opts []FeatureOption) (FeatureInfo, error) {
	f, ok := FeatureByKey(feature)
	if !ok {
		return FeatureInfo{}, fmt.Errorf("%w: %q is not a composable feature", service.ErrValidation, feature)
	}
	floor, err := entitlement.Floor(ctx)
	if err != nil {
		return FeatureInfo{}, err
	}
	free := f.ValueOf(floor)
	seen := map[string]bool{}
	hasFree := false
	for i := range opts {
		v, err := f.Normalize(opts[i].Value)
		if err != nil {
			return FeatureInfo{}, err
		}
		if seen[v] {
			return FeatureInfo{}, fmt.Errorf("%w: %s: value %s is listed twice", service.ErrValidation, feature, v)
		}
		seen[v] = true
		opts[i].Value = v
		if opts[i].Label != nil {
			if l := strings.TrimSpace(*opts[i].Label); l == "" {
				opts[i].Label = nil
			} else if len(l) > 64 {
				return FeatureInfo{}, fmt.Errorf("%w: %s: label is longer than 64 characters", service.ErrValidation, feature)
			} else {
				opts[i].Label = &l
			}
		}
		prices := map[string]int64{}
		for c, amount := range opts[i].Prices {
			code, ok := payment.NormalizeCurrency(c)
			if !ok {
				return FeatureInfo{}, fmt.Errorf("%w: %q is not a currency code", service.ErrValidation, c)
			}
			if amount < 0 || amount > 1<<31-1 {
				return FeatureInfo{}, fmt.Errorf("%w: %s: prices must be >= 0", service.ErrValidation, feature)
			}
			prices[code] = amount
		}
		opts[i].Prices = prices
		if v == free {
			hasFree = true
			for c, amount := range prices {
				if amount != 0 {
					return FeatureInfo{}, fmt.Errorf("%w: %s: the free option %s must cost 0 (%s)", service.ErrValidation, feature, v, c)
				}
			}
		}
	}
	if len(opts) > 0 && !hasFree {
		return FeatureInfo{}, fmt.Errorf("%w: %s needs a free option equal to the root value %s", service.ErrValidation, feature, free)
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return FeatureInfo{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return FeatureInfo{}, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, "DELETE FROM feature_option WHERE feature = $1", feature); err != nil {
		return FeatureInfo{}, fmt.Errorf("failed to clear feature options: %w", err)
	}
	for _, o := range opts {
		if _, err := tx.Exec(ctx, "INSERT INTO feature_option (feature, value, label, sort) VALUES ($1, $2, $3, $4)",
			feature, o.Value, o.Label, o.Sort); err != nil {
			return FeatureInfo{}, fmt.Errorf("failed to save feature option: %w", err)
		}
		for c, amount := range o.Prices {
			if _, err := tx.Exec(ctx, "INSERT INTO feature_price (feature, value, currency, amount_minor) VALUES ($1, $2, $3, $4)",
				feature, o.Value, c, amount); err != nil {
				return FeatureInfo{}, fmt.Errorf("failed to save feature price: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return FeatureInfo{}, fmt.Errorf("failed to commit feature options: %w", err)
	}
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].Sort < opts[j].Sort })
	if opts == nil {
		opts = []FeatureOption{}
	}
	return FeatureInfo{Feature: feature, Kind: f.Kind, FreeValue: free, Options: opts}, nil
}

// --- composed price ---

// Composition is what a set of limits costs when built from feature prices.
type Composition struct {
	AmountMinor int64             `json:"amountMinor"` // monthly
	Choices     map[string]string `json:"choices"`     // feature → the cheapest option covering the limit
	Missing     []string          `json:"missing"`     // features no priced option covers: the sum is a lower bound
}

// Compose prices the limits in e with the cheapest option of each feature that covers them.
func Compose(features []FeatureInfo, e entitlement.Entitlements, currency string) Composition {
	c := Composition{Choices: map[string]string{}, Missing: []string{}}
	for _, info := range features {
		f, ok := FeatureByKey(info.Feature)
		if !ok {
			continue
		}
		want := f.ValueOf(e)
		if want == info.FreeValue || f.Covers(info.FreeValue, want) {
			c.Choices[f.Key] = info.FreeValue
			continue
		}
		best, found := int64(0), false
		for _, o := range info.Options {
			price, priced := o.Prices[currency]
			if !priced || !f.Covers(o.Value, want) {
				continue
			}
			if !found || price < best {
				best, found = price, true
				c.Choices[f.Key] = o.Value
			}
		}
		if !found {
			c.Missing = append(c.Missing, f.Key)
			continue
		}
		c.AmountMinor += best
	}
	return c
}

// PlanComparison sets a plan's own monthly price next to what its limits cost when composed.
type PlanComparison struct {
	Plan          int         `json:"plan"`
	Name          string      `json:"name"`
	PriceMinor    *int64      `json:"priceMinor"` // nil = no price in this currency
	Composed      Composition `json:"composed"`
	SavingPercent int         `json:"savingPercent"` // how much less the plan costs than its composition
	CostsMore     bool        `json:"costsMore"`     // the plan costs more than composing it: a warning
}

// CompareWithComposition compares every plan's monthly price with its composed price in a currency.
func CompareWithComposition(ctx context.Context, currency string) ([]PlanComparison, error) {
	features, err := ListFeatures(ctx)
	if err != nil {
		return nil, err
	}
	plans, err := entitlement.List(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	prices, err := planPrices(ctx, conn, currency)
	conn.Release()
	if err != nil {
		return nil, err
	}
	byPlan := map[int]int64{}
	for _, p := range prices {
		byPlan[p.Plan] = p.MonthlyMinor
	}
	out := make([]PlanComparison, 0, len(plans))
	for _, p := range plans {
		cmp := PlanComparison{Plan: p.Plan, Name: p.Name, Composed: Compose(features, p, currency)}
		if price, ok := byPlan[p.Plan]; ok {
			cmp.PriceMinor = &price
			composed := cmp.Composed.AmountMinor
			if composed > 0 {
				cmp.SavingPercent = int(payment.MulDiv(composed-price, 100, composed))
			}
			cmp.CostsMore = price > composed && len(cmp.Composed.Missing) == 0
		}
		out = append(out, cmp)
	}
	return out, nil
}

// planPriceFor loads one plan's name, pricing and monthly price in a currency: its price list entry
// (fixed) or the sum of its options' feature prices (composed). ErrNotFound for an unknown plan and
// ErrValidation when it has no price in that currency.
func planPriceFor(ctx context.Context, q querier, plan int, currency string) (string, string, PlanPrice, error) {
	info, err := entitlement.GetPlanIn(ctx, q, plan, false)
	if err != nil {
		return "", "", PlanPrice{}, err
	}
	p := PlanPrice{Plan: plan, Currency: currency}
	if info.Pricing == entitlement.PricingComposed {
		features, err := listFeaturesIn(ctx, q)
		if err != nil {
			return "", "", p, err
		}
		amount, missing := priceValues(features, valuesOf(features, info.Entitlements), currency)
		if len(missing) > 0 {
			return "", "", p, fmt.Errorf("%w: plan %q has no price in %s (no %s price for %s)", service.ErrValidation, info.Name, currency, currency, strings.Join(missing, ", "))
		}
		p.MonthlyMinor = amount
		return info.Name, info.Pricing, p, nil
	}
	var monthly *int64
	err = q.QueryRow(ctx, "SELECT monthly_minor, annual_minor FROM plan_price WHERE plan = $1 AND currency = $2", plan, currency).
		Scan(&monthly, &p.AnnualMinor)
	switch {
	case errors.Is(err, pgx.ErrNoRows) || (err == nil && monthly == nil):
		return "", "", p, fmt.Errorf("%w: plan %q has no price in %s", service.ErrValidation, info.Name, currency)
	case err != nil:
		return "", "", p, fmt.Errorf("failed to load the plan price: %w", err)
	}
	p.MonthlyMinor = *monthly
	return info.Name, info.Pricing, p, nil
}
