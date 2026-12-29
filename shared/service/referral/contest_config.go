package referral

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
)

// Referral contests (docs/REFERRAL_CONTESTS.md): the top referrers of a month or a year — overall and per
// country — win a temporary multiplier on their rate-based Referral bonus for the next period. The rules
// live in the bonus formula (Config.Contests) so one editor and one value check cover both.

// Contest periods and scopes.
const (
	PeriodMonth  = "month"
	PeriodYear   = "year"
	ScopeOverall = "overall"
	ScopeCountry = "country"
)

// ContestPeriods are the periods a contest may run over, in display order.
var ContestPeriods = []string{PeriodMonth, PeriodYear}

// PeriodRules are one period's contest rules: how many places win, each place's multiplier and the fewest
// confirmed paying friends that may win at all. Winners = 0 turns the period off.
type PeriodRules struct {
	Winners      int       `json:"winners"`
	Multipliers  []float64 `json:"multipliers"` // per place; a place past the list gets the last one
	MinQualified int       `json:"minQualified"`
}

// On reports whether the period has a contest.
func (p PeriodRules) On() bool { return p.Winners > 0 && len(p.Multipliers) > 0 }

// Multiplier is the prize of a place (1-based), 0 when the place doesn't win.
func (p PeriodRules) Multiplier(rank, qualified int) float64 {
	if !p.On() || rank < 1 || rank > p.Winners || qualified < max(p.MinQualified, 1) {
		return 0
	}
	return p.Multipliers[min(rank, len(p.Multipliers))-1]
}

// ContestPeriodRules holds the rules of each period.
type ContestPeriodRules struct {
	Month PeriodRules `json:"month"`
	Year  PeriodRules `json:"year"`
}

// ContestConfig is referral_config.config.contests. Enabled is off by default; switching it on needs the
// superadmin's confirmation that the rules page was reviewed for the countries where we operate
// (ConfirmRulesReviewed; docs/REFERRAL_CONTESTS.md, "Rules / terms page").
type ContestConfig struct {
	Enabled bool               `json:"enabled"`
	Periods ContestPeriodRules `json:"periods"`
	// Scopes: "overall" and/or "country" (the bonus organization's expected country, frozen at its first
	// confirmed referral of the period).
	Scopes []string `json:"scopes"`
	// MaxMultiplier caps monthly × yearly prizes held at once (overall and country prizes don't stack).
	MaxMultiplier float64 `json:"maxMultiplier"`
	// AutoApprove: a closed period's results start without a superadmin's review (unless a winner is flagged).
	AutoApprove bool `json:"autoApprove"`
	// ExcludedCountries: organizations of these countries don't compete at all (legal).
	ExcludedCountries []string `json:"excludedCountries"`
	// ReawardOnRevocation: when a revocation after the close takes a winner's prize away, the re-ranked
	// contest's next entry gets it (true, the default; nil = true) or the place stays vacant (false).
	ReawardOnRevocation *bool `json:"reawardOnRevocation"`
	// RulesReviewedBy / RulesReviewedAt: the superadmin who confirmed, when switching contests on, that the
	// rules were reviewed for the countries where we operate, and when (set by the server).
	RulesReviewedBy *uuid.UUID `json:"rulesReviewedBy,omitempty"`
	RulesReviewedAt *time.Time `json:"rulesReviewedAt,omitempty"`
	// ConfirmRulesReviewed is input only (never stored): the editor's acknowledgement, required to switch
	// contests on.
	ConfirmRulesReviewed bool `json:"confirmRulesReviewed,omitempty"`
	// Since is when contests were last switched on (set by the server): the first contest is the first full
	// period that starts at or after it, so switching on mid-month never produces a partial contest.
	Since *time.Time `json:"since,omitempty"`
}

// DefaultContestConfig is the doc's default: monthly 2× (at least 3 friends) and yearly 4× (at least 10),
// one winner each, overall and per country, at most 8× — and switched off.
func DefaultContestConfig() ContestConfig {
	return ContestConfig{
		Periods: ContestPeriodRules{
			Month: PeriodRules{Winners: 1, Multipliers: []float64{2}, MinQualified: 3},
			Year:  PeriodRules{Winners: 1, Multipliers: []float64{4}, MinQualified: 10},
		},
		Scopes:              []string{ScopeOverall, ScopeCountry},
		MaxMultiplier:       8,
		ExcludedCountries:   []string{},
		ReawardOnRevocation: boolp(true),
	}
}

func boolp(b bool) *bool { return &b }

// Reawards reports whether a prize a revocation took away passes to the next entry (nil = true: contests
// closed before the setting existed).
func (c ContestConfig) Reawards() bool { return c.ReawardOnRevocation == nil || *c.ReawardOnRevocation }

// ContestRules returns the formula's contest rules (the defaults, switched off, when it has none).
func (c Config) ContestRules() ContestConfig {
	if c.Contests == nil {
		return DefaultContestConfig()
	}
	r := *c.Contests
	if r.Scopes == nil {
		r.Scopes = []string{}
	}
	if r.ExcludedCountries == nil {
		r.ExcludedCountries = []string{}
	}
	r.ReawardOnRevocation = boolp(r.Reawards())
	r.ConfirmRulesReviewed = false
	return r
}

// Rules returns one period's rules.
func (c ContestConfig) Rules(period string) PeriodRules {
	if period == PeriodYear {
		return c.Periods.Year
	}
	return c.Periods.Month
}

// HasScope reports whether a scope is on.
func (c ContestConfig) HasScope(scope string) bool { return slices.Contains(c.Scopes, scope) }

// Excluded reports whether organizations of a country may not compete.
func (c ContestConfig) Excluded(country string) bool {
	return country != "" && slices.Contains(c.ExcludedCountries, strings.ToUpper(country))
}

// mult100 is a multiplier in hundredths (2× = 200), the unit grant arithmetic uses.
func mult100(m float64) int64 { return int64(math.Round(m * 100)) }

// Stack combines the best monthly and the best yearly multiplier held at once (each ≥ 1), capped at
// MaxMultiplier: monthly and yearly prizes stack multiplicatively, overall and country ones don't stack.
func (c ContestConfig) Stack(month, year float64) float64 {
	m := max(month, 1) * max(year, 1)
	if c.MaxMultiplier >= 1 && m > c.MaxMultiplier {
		m = c.MaxMultiplier
	}
	return math.Round(m*100) / 100
}

func (c ContestConfig) validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: contests: "+format, append([]any{service.ErrValidation}, a...)...)
	}
	if c.MaxMultiplier < 1 || c.MaxMultiplier > 99 {
		return bad("maxMultiplier must be between 1 and 99")
	}
	for _, p := range ContestPeriods {
		r := c.Rules(p)
		if r.Winners < 0 || r.Winners > 10 {
			return bad("%s winners must be between 0 and 10", p)
		}
		if r.MinQualified < 1 || r.MinQualified > 10000 {
			return bad("%s minQualified must be between 1 and 10000", p)
		}
		if r.Winners > 0 && len(r.Multipliers) == 0 {
			return bad("%s needs a multiplier for its winners", p)
		}
		if len(r.Multipliers) > 10 {
			return bad("%s has more than 10 multipliers", p)
		}
		for i, m := range r.Multipliers {
			if m <= 1 || m > c.MaxMultiplier || m > 99.99 {
				return bad("%s multipliers must be above 1 and at most maxMultiplier (%.2f)", p, c.MaxMultiplier)
			}
			if i > 0 && m > r.Multipliers[i-1] {
				return bad("%s multipliers must not grow with the place (#%d gets more than #%d)", p, i+1, i)
			}
		}
	}
	for _, s := range c.Scopes {
		if s != ScopeOverall && s != ScopeCountry {
			return bad("scope %q is unknown (overall, country)", s)
		}
	}
	for _, cc := range c.ExcludedCountries {
		if len(cc) != 2 || strings.ToUpper(cc) != cc {
			return bad("excluded country %q must be an upper-case ISO-3166 alpha-2 code", cc)
		}
	}
	return nil
}

// --- periods (UTC calendar, like billing) ----------------------------------------------------------------

// PeriodBounds returns the period of kind containing t: [start, end) in UTC.
func PeriodBounds(period string, t time.Time) (time.Time, time.Time) {
	t = t.UTC()
	if period == PeriodYear {
		s := time.Date(t.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
		return s, s.AddDate(1, 0, 0)
	}
	s := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	return s, s.AddDate(0, 1, 0)
}

// firstFullPeriod is the first period of kind that starts at or after t.
func firstFullPeriod(period string, t time.Time) time.Time {
	s, e := PeriodBounds(period, t)
	if s.Equal(t.UTC()) {
		return s
	}
	return e
}

// prizeEnd is when a prize won in the period starting at start ends: the end of the following period.
func prizeEnd(period string, contestEnd time.Time) time.Time {
	_, e := PeriodBounds(period, contestEnd)
	return e
}

// --- the prize's value check ---------------------------------------------------------------------------

// PrizeValue is the worst case of one prize (a place's multiplier, or monthly × yearly stacked) as a share of
// what the winner's friends pay: an organization at the cap whose friends all pay the minimum.
type PrizeValue struct {
	Period     string  `json:"period"` // month | year | stacked
	Place      int     `json:"place"`  // 0 for stacked
	Multiplier float64 `json:"multiplier"`
	Percent    float64 `json:"percent"`
	OK         bool    `json:"ok"`
}

// prizePercent prices a multiplier m for one currency: an organization with MaxReferrals active friends all
// paying the minimum gets floor(Σ rate deltas × (m − 1)) per feature, clamped by what the ceiling leaves above
// the rate bonus and the step bonus, priced at the dearest step, divided by what those friends pay.
func prizePercent(c Config, cur string, minPay int64, units map[string]float64, m float64) float64 {
	n := int64(max(c.MaxReferrals, 1))
	if minPay <= 0 || m <= 1 {
		return 0
	}
	boost := int64(c.StepBonus.BoostPercent(int(n)))
	value := 0.0
	for f, d := range c.Deltas(cur, minPay) {
		base := int64(d) * n
		prize := base * (mult100(m) - 100) / 100
		if ceil, ok := c.Ceiling[f]; ok {
			head := int64(ceil) - base - base*boost/100
			prize = min(prize, max(head, 0))
		}
		value += float64(prize) * units[f]
	}
	return value / float64(n*minPay) * 100
}

// contestCheck adds the prizes' value check to one currency (only while contests are on): each place's
// multiplier must stay within referral.max_value_percent; monthly × yearly stacked is shown, not refused
// (rare, and bounded by maxMultiplier and the ceiling).
func contestCheck(c Config, cv *CurrencyValue, units map[string]float64, limit int) {
	rules := c.ContestRules()
	if !rules.Enabled || !cv.Earns || cv.MinPaymentMinor == nil {
		return
	}
	best := map[string]float64{}
	for _, p := range ContestPeriods {
		r := rules.Rules(p)
		if !r.On() {
			continue
		}
		for i := 0; i < r.Winners; i++ {
			m := r.Multipliers[min(i, len(r.Multipliers)-1)]
			best[p] = max(best[p], m)
			pv := PrizeValue{Period: p, Place: i + 1, Multiplier: m, Percent: round2(prizePercent(c, cv.Currency, *cv.MinPaymentMinor, units, m))}
			pv.OK = pv.Percent <= float64(limit)
			if !pv.OK {
				cv.Problems = append(cv.Problems, fmt.Sprintf("in %s the %s contest prize for #%d (%.2f×) is worth %.2f%% of what the winner's friends pay, above the %d%% limit (referral.max_value_percent)",
					cv.Currency, p, i+1, m, pv.Percent, limit))
			}
			cv.Prizes = append(cv.Prizes, pv)
		}
	}
	if best[PeriodMonth] > 0 && best[PeriodYear] > 0 {
		m := rules.Stack(best[PeriodMonth], best[PeriodYear])
		pv := PrizeValue{Period: "stacked", Multiplier: m, Percent: round2(prizePercent(c, cv.Currency, *cv.MinPaymentMinor, units, m))}
		pv.OK = pv.Percent <= float64(limit)
		cv.PrizeStacked = &pv
		if !pv.OK {
			cv.Notes = append(cv.Notes, fmt.Sprintf("monthly and yearly prizes held at once (%.2f×) would be worth %.2f%% in %s; rare, bounded by maxMultiplier and the ceilings", m, pv.Percent, cv.Currency))
		}
	}
}
