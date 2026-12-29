package payment

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Rule offers providers, in order of preference, to customers billed in one country.
type Rule struct {
	Country   string   `json:"country"`   // ISO-3166 alpha-2, upper case
	Providers []string `json:"providers"` // provider names, most preferred first
}

// Rules are the geo routing of checkouts: a billing country's rule, else Default. Stored as the
// platform setting billing.provider_rules (JSON) and edited by superadmins in System settings.
type Rules struct {
	Rules   []Rule   `json:"rules"`
	Default []string `json:"default"`
}

// DefaultRules apply while the setting is absent: Israel through the Israeli processors and PayPal,
// everyone else through Paddle (a merchant of record that handles VAT/sales tax worldwide).
func DefaultRules() Rules {
	return Rules{
		Rules:   []Rule{{Country: "IL", Providers: []string{"cardcom", "tranzila", "paypal"}}},
		Default: []string{"paddle"},
	}
}

var countryRe = regexp.MustCompile(`^[A-Z]{2}$`)

// NormalizeCountry upper-cases and checks an ISO-3166 alpha-2 code.
func NormalizeCountry(s string) (string, bool) {
	c := strings.ToUpper(strings.TrimSpace(s))
	return c, countryRe.MatchString(c)
}

// ParseRules reads the stored JSON; empty means DefaultRules.
func ParseRules(raw string) (Rules, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultRules(), nil
	}
	var r Rules
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return Rules{}, fmt.Errorf("invalid payment provider rules: %w", err)
	}
	return r.Normalize()
}

// Normalize upper-cases countries and lower-cases provider names, and checks that countries are valid and
// not repeated, and that every provider name is known (see Names) and listed once per rule.
func (r Rules) Normalize() (Rules, error) {
	known := map[string]bool{}
	for _, k := range Names() {
		known[k] = true
	}
	names := func(where string, in []string) ([]string, error) {
		out := []string{}
		seen := map[string]bool{}
		for _, n := range in {
			n = strings.ToLower(strings.TrimSpace(n))
			if n == "" {
				continue
			}
			if !known[n] {
				return nil, fmt.Errorf("%s: unknown payment provider %q", where, n)
			}
			if seen[n] {
				return nil, fmt.Errorf("%s: %q is listed twice", where, n)
			}
			seen[n] = true
			out = append(out, n)
		}
		return out, nil
	}
	out := Rules{Rules: []Rule{}}
	countries := map[string]bool{}
	for _, rule := range r.Rules {
		c, ok := NormalizeCountry(rule.Country)
		if !ok {
			return Rules{}, fmt.Errorf("%q is not a country code (ISO-3166 alpha-2, e.g. IL)", rule.Country)
		}
		if countries[c] {
			return Rules{}, fmt.Errorf("%s has more than one rule", c)
		}
		countries[c] = true
		ps, err := names(c, rule.Providers)
		if err != nil {
			return Rules{}, err
		}
		if len(ps) == 0 {
			return Rules{}, fmt.Errorf("%s: choose at least one payment provider", c)
		}
		out.Rules = append(out.Rules, Rule{Country: c, Providers: ps})
	}
	var err error
	if out.Default, err = names("default", r.Default); err != nil {
		return Rules{}, err
	}
	return out, nil
}

// For returns the configured providers offered to a billing country, most preferred first: the country's
// rule, else the default list, else the registry's default provider (PAYMENT_PROVIDER), else the fake
// provider when not live. Empty when nothing is configured (a live deployment with no usable provider).
func (r Rules) For(country string, reg *Registry) []string {
	pick := func(list []string) []string {
		out := []string{}
		for _, n := range list {
			if _, ok := reg.Get(n); ok {
				out = append(out, n)
			}
		}
		return out
	}
	c, _ := NormalizeCountry(country)
	for _, rule := range r.Rules {
		if rule.Country == c {
			if l := pick(rule.Providers); len(l) > 0 {
				return l
			}
			break
		}
	}
	if l := pick(r.Default); len(l) > 0 {
		return l
	}
	if l := pick([]string{reg.DefaultName()}); len(l) > 0 {
		return l
	}
	if !Live() {
		return pick([]string{FakeName})
	}
	return []string{}
}
