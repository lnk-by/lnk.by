package referral

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/settings"
)

// RateFeatures are the numeric capabilities the formula may reward (docs/REFERRALS.md, "Rewardable
// capabilities"), by rate (per unit of payment) or per N active referrals (PerReferrals).
var RateFeatures = []string{"max_short_urls", "max_landing_pages", "max_campaigns", "max_routers", "max_notification_subscriptions",
	"storage_mb", "max_api_tokens", "max_brand_protections", "max_seats", "assistant_questions_monthly", "max_monitored_hosts"}

// MilestoneFeatures are the on/off capabilities a milestone may grant.
var MilestoneFeatures = []string{"custom_keys", "custom_qr", "qr_stats", "city_stats", "link_passwords", "smart_routing", "custom_qr_refs"}

// Config is the single global bonus formula (referral_config 'default').
type Config struct {
	// MaxReferrals is the cap: referrals with an active bonus at once, per bonus organization.
	MaxReferrals int `json:"maxReferrals"`
	// HoldDays between the qualifying payment and the bonus becoming active.
	HoldDays int `json:"holdDays"`
	// Rates: currency -> feature -> units granted per 100 major units of the invitee's monthly-equivalent
	// payment (1000 for max_short_urls = 10 links per $1). Integers keep the arithmetic exact.
	Rates map[string]map[string]int `json:"rates"`
	// MaxCounted is the per-referral cap: at most this monthly-equivalent payment (minor units) counts,
	// per currency. A currency without an entry has no cap (the ceiling still applies).
	MaxCounted map[string]int64 `json:"maxCounted"`
	// Milestones: on/off feature -> granted while the bonus organization has at least N active referrals.
	Milestones map[string]int `json:"milestones"`
	// PerReferrals: numeric feature -> +1 unit for every N active referrals of the bonus organization (0 =
	// off) — for capabilities too dear per unit to grant by rate (API tokens, brand protections, seats).
	PerReferrals map[string]int `json:"perReferrals"`
	// PerReferralUnits: numeric feature -> units each per-referral step adds (missing or 0 = 1), e.g. +50
	// assistant questions a month for every 10 active referrals.
	PerReferralUnits map[string]int `json:"perReferralUnits,omitempty"`
	// StepBonus ("on the house"): the rate-based bonus grows by Percent for every Every active referrals.
	StepBonus StepBonus `json:"stepBonus"`
	// Ceiling is the read-time safety net: the most referral bonus per numeric feature an organization may
	// have in total (entitlement resolution clamps to it; rates, per-referral steps and the step bonus
	// together).
	Ceiling map[string]int `json:"ceiling"`
	// Contests: the monthly / yearly referral contests (docs/REFERRAL_CONTESTS.md); nil = the defaults,
	// switched off (ContestRules).
	Contests *ContestConfig `json:"contests,omitempty"`
}

// StepBonus is the "on the house" step: +Percent on an organization's whole rate-based Referral bonus for
// every Every active referrals (docs/REFERRALS.md, "The step bonus"). Milestones and per-referral steps are
// not boosted. Every = 0 turns it off; MaxSteps = 0 means no limit of its own (the cap of active referrals
// and the ceiling bound it).
type StepBonus struct {
	Every    int `json:"every"`
	Percent  int `json:"percent"`
	MaxSteps int `json:"maxSteps"`
}

// Steps is how many steps an organization with active referrals has reached.
func (b StepBonus) Steps(active int) int {
	if b.Every <= 0 || b.Percent <= 0 || active <= 0 {
		return 0
	}
	n := active / b.Every
	if b.MaxSteps > 0 && n > b.MaxSteps {
		n = b.MaxSteps
	}
	return n
}

// BoostPercent is the extra share of the rate-based bonus at active referrals (25 per step by default).
func (b StepBonus) BoostPercent(active int) int { return b.Steps(active) * b.Percent }

// UnitsPerStep is what one per-referral step of a feature adds (PerReferralUnits, default 1).
func (c Config) UnitsPerStep(feature string) int {
	if u := c.PerReferralUnits[feature]; u > 0 {
		return u
	}
	return 1
}

// StepUnits is what a per-referral step adds at active referrals: +UnitsPerStep for every N.
func (c Config) StepUnits(feature string, active int) int {
	n := c.PerReferrals[feature]
	if n <= 0 || active <= 0 {
		return 0
	}
	return active / n * c.UnitsPerStep(feature)
}

// Settings are the referral platform settings (System settings).
type Settings struct {
	Enabled         bool             `json:"enabled"`
	MinPayment      map[string]int64 `json:"minPayment"` // currency -> minor units, monthly equivalent
	MaxValuePercent int              `json:"maxValuePercent"`
	ResumeWindow    time.Duration    `json:"-"`
	InviteTTL       time.Duration    `json:"-"`
	InvitesPerDay   int              `json:"invitesPerDay"`
	MaxPerMonth     int              `json:"maxPerMonth"`
	ResumeDays      int              `json:"resumeDays"`
	InviteDays      int              `json:"inviteDays"`
}

// GetSettings reads the referral settings.
func GetSettings(ctx context.Context) Settings {
	s := Settings{
		Enabled:         settings.Bool(ctx, settings.KeyReferralEnabled),
		MaxValuePercent: 35,
		ResumeWindow:    settings.Duration(ctx, settings.KeyReferralResumeWindow),
		InviteTTL:       settings.Duration(ctx, settings.KeyReferralInviteTTL),
		InvitesPerDay:   20,
		MaxPerMonth:     5,
	}
	if m, err := settings.ParseMoneyList(settings.Value(ctx, settings.KeyReferralMinPayment)); err == nil {
		s.MinPayment = m
	} else {
		s.MinPayment = map[string]int64{}
	}
	if n, ok := settings.Int(ctx, settings.KeyReferralMaxValuePercent); ok && n >= 0 && n <= 100 {
		s.MaxValuePercent = n
	}
	if n, ok := settings.Int(ctx, settings.KeyReferralInvitesPerDay); ok && n >= 0 {
		s.InvitesPerDay = n
	}
	if n, ok := settings.Int(ctx, settings.KeyReferralMaxPerMonth); ok && n >= 0 {
		s.MaxPerMonth = n
	}
	s.ResumeDays = int(s.ResumeWindow / (24 * time.Hour))
	s.InviteDays = int(s.InviteTTL / (24 * time.Hour))
	return s
}

// DefaultConfig is the seeded formula (migrations 0051, 0057, 0059, 0064 and 0069); used when the row is
// missing. Worth 36.04 % of the payment in USD with the seeded feature prices, the step bonus included
// (docs/REFERRALS.md, "Default numbers and their value"; TestEvaluateDefaultConfig), under the default 37 %
// limit (35 % before the monitored-host prize, docs/LINK_HEALTH.md). Every
// count- or on/off-limited capability the grant layer supports is earnable, so every limited screen can
// offer the invite.
func DefaultConfig() Config {
	return Config{
		MaxReferrals: 10,
		HoldDays:     30,
		Rates: map[string]map[string]int{"USD": {
			"max_short_urls": 1000, "max_landing_pages": 30, "max_campaigns": 10,
			"max_routers": 5, "max_notification_subscriptions": 2, "storage_mb": 500,
		}},
		MaxCounted:   map[string]int64{"USD": 10000},
		Milestones:   map[string]int{"custom_keys": 3, "link_passwords": 10, "custom_qr": 10, "qr_stats": 10},
		PerReferrals: map[string]int{"max_api_tokens": 10, "max_brand_protections": 10, "max_seats": 10, "assistant_questions_monthly": 10,
			// +1 monitored host for every paying friend (docs/LINK_HEALTH.md): 10¢ (0→10 hosts: $1 / 10) per $9 = 1.11 %
			"max_monitored_hosts": 1},
		// +50 assistant questions a month for every 10 paying friends: one question is valued at 0.5¢ (the
		// dearest feature-price step), so 2.5¢ per referral, 0.28 % of a $9 payment
		PerReferralUnits: map[string]int{"assistant_questions_monthly": 50},
		StepBonus:        StepBonus{Every: 10, Percent: 25},
		Ceiling: map[string]int{
			"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 150,
			"max_routers": 75, "max_notification_subscriptions": 30, "storage_mb": 7500,
			"max_api_tokens": 5, "max_brand_protections": 5, "max_seats": 5, "assistant_questions_monthly": 50,
			"max_monitored_hosts": 10,
		},
	}
}

func (c *Config) normalize() {
	if c.Rates == nil {
		c.Rates = map[string]map[string]int{}
	}
	if c.MaxCounted == nil {
		c.MaxCounted = map[string]int64{}
	}
	if c.Milestones == nil {
		c.Milestones = map[string]int{}
	}
	if c.PerReferrals == nil {
		c.PerReferrals = map[string]int{}
	}
	if c.PerReferralUnits == nil {
		c.PerReferralUnits = map[string]int{}
	}
	if c.Ceiling == nil {
		c.Ceiling = map[string]int{}
	}
	if c.Contests != nil && c.Contests.ReawardOnRevocation == nil {
		c.Contests.ReawardOnRevocation = boolp(true) // the default (and the behaviour before the setting existed)
	}
}

// querier is satisfied by *pgxpool.Conn and pgx.Tx.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func loadConfig(ctx context.Context, q querier) (Config, error) {
	var raw []byte
	err := q.QueryRow(ctx, "SELECT config FROM referral_config WHERE id = 'default'").Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("failed to read the referral bonus config: %w", err)
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("failed to read the referral bonus config: %w", err)
	}
	c.normalize()
	return c, nil
}

// GetConfig reads the bonus formula.
func GetConfig(ctx context.Context) (Config, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Config{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return loadConfig(ctx, conn)
}

// MonthlyEquivalent is what a subscription costs per month: annual / 12 (floor).
func MonthlyEquivalent(amountMinor int64, yearly bool) int64 {
	if yearly {
		return amountMinor / 12
	}
	return amountMinor
}

// Deltas computes the per-referral bonus for an invitee paying monthlyMinor in currency: per rate
// feature, floor(rate × counted / (100 × 10^digits)), counted = monthlyMinor capped at MaxCounted. A
// currency without rates earns nothing (empty map). Features that come to 0 are left out.
func (c Config) Deltas(currency string, monthlyMinor int64) map[string]int {
	out := map[string]int{}
	rates := c.Rates[strings.ToUpper(currency)]
	if len(rates) == 0 || monthlyMinor <= 0 {
		return out
	}
	counted := monthlyMinor
	if m, ok := c.MaxCounted[strings.ToUpper(currency)]; ok && m >= 0 && counted > m {
		counted = m
	}
	den := int64(100)
	for i := 0; i < payment.MinorDigits(currency); i++ {
		den *= 10
	}
	for _, f := range RateFeatures {
		r := rates[f]
		if r <= 0 {
			continue
		}
		if n := int64(r) * counted / den; n > 0 {
			out[f] = int(n)
		}
	}
	return out
}

// Earns reports whether a currency has any rate (a currency without rates earns nothing).
func (c Config) Earns(currency string) bool {
	for _, r := range c.Rates[strings.ToUpper(currency)] {
		if r > 0 {
			return true
		}
	}
	return false
}

// --- the value check -----------------------------------------------------------------------------------

// FeatureValue is one rate priced with the feature prices.
type FeatureValue struct {
	Feature    string  `json:"feature"`
	RatePer100 int     `json:"ratePer100"`
	UnitMinor  float64 `json:"unitMinor"` // price of one unit, minor units per month (the dearest priced step)
	Percent    float64 `json:"percent"`   // the bonus value as a share of the payment
	Priced     bool    `json:"priced"`
}

// MilestoneValue is one milestone priced with the feature prices.
type MilestoneValue struct {
	Feature    string  `json:"feature"`
	At         int     `json:"at"`
	PriceMinor int64   `json:"priceMinor"`
	Percent    float64 `json:"percent"` // price spread over the At referrals, as a share of the minimum payment
	Priced     bool    `json:"priced"`
}

// StepValue is one per-referral step ("+1 API token for every 3 active referrals") priced with the feature
// prices: one unit spread over the Every referrals that earn it, as a share of the minimum payment.
type StepValue struct {
	Feature   string  `json:"feature"`
	Every     int     `json:"every"`
	Units     int     `json:"units"` // added per step (PerReferralUnits, default 1)
	UnitMinor float64 `json:"unitMinor"`
	Percent   float64 `json:"percent"`
	Priced    bool    `json:"priced"`
}

// Example is the bonus for one monthly-equivalent payment.
type Example struct {
	MonthlyMinor int64          `json:"monthlyMinor"`
	Deltas       map[string]int `json:"deltas"`
	ValueMinor   int64          `json:"valueMinor"`
}

// CurrencyValue is the value check for one currency.
type CurrencyValue struct {
	Currency         string           `json:"currency"`
	Earns            bool             `json:"earns"`
	MinPaymentMinor  *int64           `json:"minPaymentMinor"`
	MaxCountedMinor  *int64           `json:"maxCountedMinor"`
	Features         []FeatureValue   `json:"features"`
	Milestones       []MilestoneValue `json:"milestones"`
	Steps            []StepValue      `json:"steps"`
	RatePercent      float64          `json:"ratePercent"`
	MilestonePercent float64          `json:"milestonePercent"`
	StepPercent      float64          `json:"stepPercent"`
	// BoostSteps / BoostPercent: the most step-bonus steps an organization can reach (the cap of active
	// referrals, MaxSteps) and what they add to the rate share in the worst case (RatePercent × steps ×
	// percent / 100).
	BoostSteps    int       `json:"boostSteps"`
	BoostPercent  float64   `json:"boostPercent"`
	TotalPercent  float64   `json:"totalPercent"`
	MaxValueMinor *int64    `json:"maxValueMinor"` // the most one referral may be worth (at MaxCounted, step bonus included)
	Examples      []Example `json:"examples"`
	// Prizes: the contest prizes' value check per place (while contests are on); PrizeStacked: a monthly and
	// a yearly prize held at once (shown, not refused).
	Prizes       []PrizeValue `json:"prizes"`
	PrizeStacked *PrizeValue  `json:"prizeStacked"`
	OK           bool         `json:"ok"`
	Problems     []string     `json:"problems"` // refuse the config
	Notes        []string     `json:"notes"`    // shown, not refused
}

// Evaluation is the config with its live value check.
type Evaluation struct {
	Config     Config          `json:"config"`
	Settings   Settings        `json:"settings"`
	Currencies []CurrencyValue `json:"currencies"`
	OK         bool            `json:"ok"`
}

type step struct {
	value int64
	price int64
}

// unitPrices returns, per feature and currency, the dearest per-unit price of the feature's finite
// option steps — a plan-independent, conservative price for one unit of bonus.
func unitPrices(ctx context.Context, q querier) (map[string]map[string]float64, map[string]map[string]int64, error) {
	rows, err := q.Query(ctx, "SELECT feature, value, currency, amount_minor FROM feature_price")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read feature prices: %w", err)
	}
	defer rows.Close()
	steps := map[string]map[string][]step{} // currency -> feature -> steps
	flags := map[string]map[string]int64{}  // currency -> feature -> price(true) - price(false)
	for rows.Next() {
		var f, v, cur string
		var amt int64
		if err := rows.Scan(&f, &v, &cur, &amt); err != nil {
			return nil, nil, err
		}
		if flags[cur] == nil {
			flags[cur] = map[string]int64{}
			steps[cur] = map[string][]step{}
		}
		switch v {
		case "true":
			flags[cur][f] += amt
			continue
		case "false":
			flags[cur][f] -= amt
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			continue // unlimited or not a count
		}
		steps[cur][f] = append(steps[cur][f], step{n, amt})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	units := map[string]map[string]float64{}
	for cur, fs := range steps {
		units[cur] = map[string]float64{}
		for f, ss := range fs {
			sort.Slice(ss, func(i, j int) bool { return ss[i].value < ss[j].value })
			best := 0.0
			for i := 1; i < len(ss); i++ {
				dv := ss[i].value - ss[i-1].value
				dp := ss[i].price - ss[i-1].price
				if dv > 0 && dp > 0 {
					if u := float64(dp) / float64(dv); u > best {
						best = u
					}
				}
			}
			if best > 0 {
				units[cur][f] = best
			}
		}
	}
	return units, flags, nil
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

// Evaluate prices the formula in every relevant currency (those with rates, a minimum payment, or offered
// at checkout) and checks it against referral.max_value_percent.
func Evaluate(ctx context.Context, c Config, s Settings) (Evaluation, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return Evaluation{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return evaluate(ctx, conn, c, s)
}

func evaluate(ctx context.Context, q querier, c Config, s Settings) (Evaluation, error) {
	c.normalize()
	units, flags, err := unitPrices(ctx, q)
	if err != nil {
		return Evaluation{}, err
	}
	curs := map[string]bool{}
	for cur := range c.Rates {
		curs[cur] = true
	}
	for cur := range s.MinPayment {
		curs[cur] = true
	}
	for _, cur := range settings.Currencies(settings.Value(ctx, settings.KeyBillingCurrencies)) {
		curs[cur] = true
	}
	list := make([]string, 0, len(curs))
	for cur := range curs {
		list = append(list, cur)
	}
	sort.Strings(list)

	ev := Evaluation{Config: c, Settings: s, OK: true, Currencies: []CurrencyValue{}}
	for _, cur := range list {
		cv := CurrencyValue{Currency: cur, Earns: c.Earns(cur), OK: true, Features: []FeatureValue{}, Milestones: []MilestoneValue{}, Steps: []StepValue{},
			Examples: []Example{}, Problems: []string{}, Notes: []string{}, Prizes: []PrizeValue{}}
		if m, ok := s.MinPayment[cur]; ok {
			cv.MinPaymentMinor = &m
		}
		if m, ok := c.MaxCounted[cur]; ok {
			cv.MaxCountedMinor = &m
		}
		digits := 1.0
		for i := 0; i < payment.MinorDigits(cur); i++ {
			digits *= 10
		}
		for _, f := range RateFeatures {
			r := c.Rates[cur][f]
			if r <= 0 {
				continue
			}
			fv := FeatureValue{Feature: f, RatePer100: r}
			if u, ok := units[cur][f]; ok {
				fv.UnitMinor, fv.Priced = math.Round(u*10000)/10000, true
				// value share = units per payment × unit price / payment = r/(100·10^d) × u × 100 %
				fv.Percent = float64(r) * u / digits
				cv.RatePercent += fv.Percent
			} else {
				cv.Problems = append(cv.Problems, fmt.Sprintf("%s has no feature prices in %s, so its bonus can't be valued", f, cur))
			}
			fv.Percent = round2(fv.Percent)
			cv.Features = append(cv.Features, fv)
		}
		names := make([]string, 0, len(c.Milestones))
		for f := range c.Milestones {
			names = append(names, f)
		}
		sort.Strings(names)
		for _, f := range names {
			at := c.Milestones[f]
			if at <= 0 {
				continue
			}
			mv := MilestoneValue{Feature: f, At: at}
			if p, ok := flags[cur][f]; ok && p > 0 {
				mv.PriceMinor, mv.Priced = p, true
				if cv.MinPaymentMinor != nil && *cv.MinPaymentMinor > 0 {
					mv.Percent = float64(p) / float64(at) / float64(*cv.MinPaymentMinor) * 100
					cv.MilestonePercent += mv.Percent
				}
			} else if cv.MinPaymentMinor != nil {
				cv.Notes = append(cv.Notes, fmt.Sprintf("%s has no price in %s; the milestone is not valued", f, cur))
			}
			mv.Percent = round2(mv.Percent)
			cv.Milestones = append(cv.Milestones, mv)
		}
		for _, f := range RateFeatures {
			every := c.PerReferrals[f]
			if every <= 0 {
				continue
			}
			sv := StepValue{Feature: f, Every: every, Units: c.UnitsPerStep(f)}
			if u, ok := units[cur][f]; ok {
				sv.UnitMinor, sv.Priced = math.Round(u*10000)/10000, true
				if cv.MinPaymentMinor != nil && *cv.MinPaymentMinor > 0 {
					sv.Percent = u * float64(sv.Units) / float64(every) / float64(*cv.MinPaymentMinor) * 100
					cv.StepPercent += sv.Percent
				}
			} else if cv.MinPaymentMinor != nil {
				cv.Problems = append(cv.Problems, fmt.Sprintf("%s has no feature prices in %s, so its per-referral step can't be valued", f, cur))
			}
			sv.Percent = round2(sv.Percent)
			cv.Steps = append(cv.Steps, sv)
		}
		// the step bonus at its worst: every referral of a full organization boosted by the most steps
		cv.BoostSteps = c.StepBonus.Steps(c.MaxReferrals)
		boost := cv.RatePercent * float64(cv.BoostSteps*c.StepBonus.Percent) / 100
		rawRate := cv.RatePercent + boost
		cv.TotalPercent = round2(cv.RatePercent + boost + cv.MilestonePercent + cv.StepPercent)
		cv.RatePercent, cv.MilestonePercent, cv.StepPercent, cv.BoostPercent = round2(cv.RatePercent), round2(cv.MilestonePercent), round2(cv.StepPercent), round2(boost)
		switch {
		case !cv.Earns:
			cv.Notes = append(cv.Notes, "no rates in "+cur+": referrals paying in "+cur+" earn nothing")
		case cv.MinPaymentMinor == nil:
			cv.Notes = append(cv.Notes, "no minimum payment in "+cur+" (referral.min_payment): referrals paying in "+cur+" never qualify")
		}
		if cv.Earns && cv.TotalPercent > float64(s.MaxValuePercent) {
			cv.Problems = append(cv.Problems, fmt.Sprintf("in %s a referral's bonus is worth %.2f%% of the payment, above the %d%% limit (referral.max_value_percent)",
				cur, cv.TotalPercent, s.MaxValuePercent))
		}
		if cv.MaxCountedMinor != nil && cv.Earns {
			v := int64(math.Round(rawRate * float64(*cv.MaxCountedMinor) / 100))
			cv.MaxValueMinor = &v
		}
		if cv.Earns {
			pays := []int64{}
			if cv.MinPaymentMinor != nil {
				pays = append(pays, *cv.MinPaymentMinor)
			}
			ten := int64(digits) * 10
			pays = append(pays, ten, ten*10)
			if cv.MaxCountedMinor != nil {
				pays = append(pays, *cv.MaxCountedMinor*2)
			}
			seen := map[int64]bool{}
			for _, p := range pays {
				if seen[p] {
					continue
				}
				seen[p] = true
				ex := Example{MonthlyMinor: p, Deltas: c.Deltas(cur, p)}
				val := 0.0
				for f, d := range ex.Deltas {
					val += float64(d) * units[cur][f]
				}
				ex.ValueMinor = int64(val + 0.5)
				cv.Examples = append(cv.Examples, ex)
			}
		}
		contestCheck(c, &cv, units[cur], s.MaxValuePercent)
		cv.OK = len(cv.Problems) == 0
		ev.OK = ev.OK && cv.OK
		ev.Currencies = append(ev.Currencies, cv)
	}
	return ev, nil
}

// validate checks the shape of a config (the value check is separate).
func (c Config) validate() error {
	if c.MaxReferrals < 0 || c.MaxReferrals > 1000 {
		return fmt.Errorf("%w: maxReferrals must be between 0 and 1000", service.ErrValidation)
	}
	if c.HoldDays < 0 || c.HoldDays > 365 {
		return fmt.Errorf("%w: holdDays must be between 0 and 365", service.ErrValidation)
	}
	isRate := map[string]bool{}
	for _, f := range RateFeatures {
		isRate[f] = true
	}
	for cur, rates := range c.Rates {
		if code, ok := payment.NormalizeCurrency(cur); !ok || code != cur {
			return fmt.Errorf("%w: %q is not an upper-case currency code", service.ErrValidation, cur)
		}
		for f, r := range rates {
			if !isRate[f] {
				return fmt.Errorf("%w: %s can't be a referral bonus (allowed: %s)", service.ErrValidation, f, strings.Join(RateFeatures, ", "))
			}
			if r < 0 || r > 10_000_000 {
				return fmt.Errorf("%w: the %s rate in %s must be between 0 and 10000000", service.ErrValidation, f, cur)
			}
		}
	}
	for cur, m := range c.MaxCounted {
		if code, ok := payment.NormalizeCurrency(cur); !ok || code != cur {
			return fmt.Errorf("%w: %q is not an upper-case currency code", service.ErrValidation, cur)
		}
		if m < 0 {
			return fmt.Errorf("%w: maxCounted in %s must be >= 0", service.ErrValidation, cur)
		}
	}
	isMilestone := map[string]bool{}
	for _, f := range MilestoneFeatures {
		isMilestone[f] = true
	}
	for f, n := range c.Milestones {
		if !isMilestone[f] {
			return fmt.Errorf("%w: %s can't be a milestone (allowed: %s)", service.ErrValidation, f, strings.Join(MilestoneFeatures, ", "))
		}
		if n < 0 {
			return fmt.Errorf("%w: the %s milestone must be >= 0 (0 = off)", service.ErrValidation, f)
		}
	}
	for f, n := range c.PerReferrals {
		if !isRate[f] {
			return fmt.Errorf("%w: %s can't be a per-referral step (allowed: %s)", service.ErrValidation, f, strings.Join(RateFeatures, ", "))
		}
		if n < 0 || n > 1000 {
			return fmt.Errorf("%w: the %s step must be between 0 and 1000 referrals (0 = off)", service.ErrValidation, f)
		}
	}
	for f, n := range c.PerReferralUnits {
		if !isRate[f] {
			return fmt.Errorf("%w: %s can't be a per-referral step (allowed: %s)", service.ErrValidation, f, strings.Join(RateFeatures, ", "))
		}
		if n < 0 || n > 100_000 {
			return fmt.Errorf("%w: the %s units per step must be between 0 and 100000 (0 = 1)", service.ErrValidation, f)
		}
	}
	if b := c.StepBonus; b.Every < 0 || b.Every > 1000 || b.Percent < 0 || b.Percent > 1000 || b.MaxSteps < 0 || b.MaxSteps > 100 {
		return fmt.Errorf("%w: the step bonus needs every 0–1000 referrals, percent 0–1000 and max steps 0–100", service.ErrValidation)
	}
	for f, n := range c.Ceiling {
		if !isRate[f] {
			return fmt.Errorf("%w: %s has no ceiling (allowed: %s)", service.ErrValidation, f, strings.Join(RateFeatures, ", "))
		}
		if n < 0 {
			return fmt.Errorf("%w: the %s ceiling must be >= 0", service.ErrValidation, f)
		}
	}
	if c.Contests != nil {
		return c.Contests.validate()
	}
	return nil
}

// SaveConfig validates the formula, refuses one whose bonus is worth more than referral.max_value_percent
// of the payment in any currency, and saves it. Existing grants keep their deltas until their next
// recompute (the invitee's next renewal or plan change) or Resync.
func SaveConfig(ctx context.Context, c Config, by uuid.UUID) (Evaluation, error) {
	c.normalize()
	if err := c.validate(); err != nil {
		return Evaluation{}, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return Evaluation{}, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	ev, err := evaluate(ctx, conn, c, GetSettings(ctx))
	if err != nil {
		return Evaluation{}, err
	}
	if !ev.OK {
		problems := []string{}
		for _, cv := range ev.Currencies {
			problems = append(problems, cv.Problems...)
		}
		return ev, fmt.Errorf("%w: %s", service.ErrValidation, strings.Join(problems, "; "))
	}
	before, err := loadConfig(ctx, conn)
	if err != nil {
		return Evaluation{}, err
	}
	var confirmed bool
	if c.Contests, confirmed, err = contestServerFields(before.Contests, c.Contests, by, time.Now()); err != nil {
		return Evaluation{}, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return Evaluation{}, err
	}
	var updatedBy any
	if by != uuid.Nil {
		updatedBy = by
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return Evaluation{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `INSERT INTO referral_config (id, config, updated_by, updated_at) VALUES ('default', $1, $2, now())
		ON CONFLICT (id) DO UPDATE SET config = $1, updated_by = $2, updated_at = now()`, raw, updatedBy); err != nil {
		return Evaluation{}, fmt.Errorf("failed to save the referral bonus config: %w", err)
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		Action: "referral_bonus.updated", ObjectType: "referral_config", ObjectID: "default",
		Changes: map[string]audit.Change{"config": {Before: before, After: c}},
	}); err != nil {
		return Evaluation{}, err
	}
	if confirmed {
		if err := audit.Record(ctx, tx, audit.Entry{
			Action: "referral.contest_rules_reviewed", ObjectType: "referral_config", ObjectID: "default",
			Changes: audit.Fields(map[string]any{"contests": "on", "rulesPage": "/referrals/contest-rules",
				"confirmed": "the contest rules were reviewed for the countries where we operate", "at": c.Contests.RulesReviewedAt.Format(time.RFC3339)}),
		}); err != nil {
			return Evaluation{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Evaluation{}, err
	}
	return ev, nil
}

// SettingsInput are the referral settings the bonus editor may change together with the formula.
type SettingsInput struct {
	Enabled         *bool            `json:"enabled"`
	MinPayment      map[string]int64 `json:"minPayment"`
	MaxValuePercent *int             `json:"maxValuePercent"`
}

func moneyList(m map[string]int64) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", strings.ToUpper(k), m[k]))
	}
	return strings.Join(parts, ",")
}

// CheckConfig runs the value check of a formula with (optionally) changed settings, saving nothing — the
// editor's live check.
func CheckConfig(ctx context.Context, c Config, in *SettingsInput) (Evaluation, error) {
	c.normalize()
	if err := c.validate(); err != nil {
		return Evaluation{}, err
	}
	return Evaluate(ctx, c, in.apply(GetSettings(ctx)))
}

func (in *SettingsInput) apply(s Settings) Settings {
	if in == nil {
		return s
	}
	if in.Enabled != nil {
		s.Enabled = *in.Enabled
	}
	if in.MinPayment != nil {
		s.MinPayment = map[string]int64{}
		for k, v := range in.MinPayment {
			s.MinPayment[strings.ToUpper(k)] = v
		}
	}
	if in.MaxValuePercent != nil {
		s.MaxValuePercent = *in.MaxValuePercent
	}
	return s
}

// SaveAll saves the settings given and the formula, after checking the formula against them; nothing is
// saved when the check fails.
func SaveAll(ctx context.Context, c Config, in *SettingsInput, by uuid.UUID) (Evaluation, error) {
	c.normalize()
	if err := c.validate(); err != nil {
		return Evaluation{}, err
	}
	before, err := GetConfig(ctx)
	if err != nil {
		return Evaluation{}, err
	}
	if err := checkContestSwitch(before.Contests, c.Contests); err != nil {
		return Evaluation{}, err // before any setting is written
	}
	s := in.apply(GetSettings(ctx))
	if s.MaxValuePercent < 0 || s.MaxValuePercent > 100 {
		return Evaluation{}, fmt.Errorf("%w: maxValuePercent must be between 0 and 100", service.ErrValidation)
	}
	for cur, v := range s.MinPayment {
		if code, ok := payment.NormalizeCurrency(cur); !ok || code != cur || v < 0 {
			return Evaluation{}, fmt.Errorf("%w: minPayment: %q must be a currency code with an amount >= 0", service.ErrValidation, cur)
		}
	}
	ev, err := Evaluate(ctx, c, s)
	if err != nil {
		return Evaluation{}, err
	}
	if !ev.OK {
		problems := []string{}
		for _, cv := range ev.Currencies {
			problems = append(problems, cv.Problems...)
		}
		return ev, fmt.Errorf("%w: %s", service.ErrValidation, strings.Join(problems, "; "))
	}
	if in != nil {
		vals := map[string]string{}
		if in.Enabled != nil {
			vals[settings.KeyReferralEnabled] = map[bool]string{true: "on", false: "off"}[*in.Enabled]
		}
		if in.MinPayment != nil {
			vals[settings.KeyReferralMinPayment] = moneyList(s.MinPayment)
		}
		if in.MaxValuePercent != nil {
			vals[settings.KeyReferralMaxValuePercent] = strconv.Itoa(s.MaxValuePercent)
		}
		for k, v := range vals {
			if err := settings.Set(ctx, k, v, by); err != nil {
				return Evaluation{}, err
			}
			audit.Log(ctx, audit.Entry{Action: "settings.updated", ObjectType: "platform_setting", ObjectID: k, Changes: audit.Fields(map[string]any{"value": v})})
		}
	}
	return SaveConfig(ctx, c, by)
}

// errRulesNotReviewed: switching contests on without confirming the rules were reviewed.
var errRulesNotReviewed = fmt.Errorf("%w: contests: to switch contests on, confirm that the contest rules (shown at /referrals/contest-rules) were reviewed for the countries where we operate", service.ErrValidation)

// switchingContestsOn reports whether a save turns contests on (they were off or absent before).
func switchingContestsOn(before, after *ContestConfig) bool {
	return after != nil && after.Enabled && (before == nil || !before.Enabled)
}

// checkContestSwitch refuses to switch contests on without the superadmin's confirmation that the rules were
// reviewed (docs/REFERRAL_CONTESTS.md, "Rules / terms page"); switching off or staying on needs none.
func checkContestSwitch(before, after *ContestConfig) error {
	if switchingContestsOn(before, after) && !after.ConfirmRulesReviewed {
		return errRulesNotReviewed
	}
	return nil
}

// contestServerFields keeps the server-owned fields of the contest rules: Since (set when contests are
// switched on, kept while they stay on, whatever the editor sent) and the rules-review confirmation (who and
// when, recorded when contests are switched on; kept afterwards as the record of the last switch-on). The
// input-only ConfirmRulesReviewed is never stored. confirmed reports a new confirmation (to audit).
func contestServerFields(before, after *ContestConfig, by uuid.UUID, now time.Time) (out *ContestConfig, confirmed bool, err error) {
	if after == nil {
		return nil, false, nil
	}
	if err := checkContestSwitch(before, after); err != nil {
		return nil, false, err
	}
	c := *after
	c.ConfirmRulesReviewed = false
	c.Since, c.RulesReviewedBy, c.RulesReviewedAt = nil, nil, nil
	if before != nil {
		c.Since, c.RulesReviewedBy, c.RulesReviewedAt = before.Since, before.RulesReviewedBy, before.RulesReviewedAt
	}
	if switchingContestsOn(before, after) || (c.Enabled && c.Since == nil) {
		t := now.UTC().Truncate(time.Second)
		c.Since = &t
	}
	if switchingContestsOn(before, after) {
		t := now.UTC().Truncate(time.Second)
		c.RulesReviewedAt = &t
		c.RulesReviewedBy = nil
		if by != uuid.Nil {
			b := by
			c.RulesReviewedBy = &b
		}
		confirmed = true
	}
	return &c, confirmed, nil
}
