package entitlement

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lnk.by/shared/service"
)

// API-token lifetimes a plan offers (the api_token_ttls entitlement): a comma-separated list of "<n>h"
// (hours), "<n>d" (days) or "never", e.g. "30d,90d,365d,never" or, for a trial, "24h,72h". The first
// is the default; a token is created with one of them.

// TokenTTL is one offered lifetime. Duration 0 means the token never expires.
type TokenTTL struct {
	Text     string // canonical: "12h", "30d" or "never"
	Duration time.Duration
}

const (
	TokenTTLNever    = "never"
	DefaultTokenTTLs = "30d,90d,365d" // where nothing is set (the resolution floor)
	maxTokenTTLHours = 87600          // 10 years
	maxTokenTTLDays  = 3650
)

// ParseTokenTTL parses one lifetime ("12h", "30d", "never"; case and spaces ignored).
func ParseTokenTTL(s string) (TokenTTL, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == TokenTTLNever {
		return TokenTTL{Text: TokenTTLNever}, nil
	}
	if len(s) < 2 {
		return TokenTTL{}, fmt.Errorf("%w: token lifetime %q: want <n>h, <n>d or never", service.ErrValidation, s)
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	unit, limit := s[len(s)-1], 0
	switch unit {
	case 'h':
		limit = maxTokenTTLHours
	case 'd':
		limit = maxTokenTTLDays
	}
	if err != nil || limit == 0 || n < 1 || n > limit {
		return TokenTTL{}, fmt.Errorf("%w: token lifetime %q: want <n>h (1 to %d), <n>d (1 to %d) or never",
			service.ErrValidation, s, maxTokenTTLHours, maxTokenTTLDays)
	}
	d := time.Duration(n) * time.Hour
	if unit == 'd' {
		d *= 24
	}
	return TokenTTL{Text: fmt.Sprintf("%d%c", n, unit), Duration: d}, nil
}

// ParseTokenTTLs parses a comma-separated list: at least one lifetime, no repeats.
func ParseTokenTTLs(list string) ([]TokenTTL, error) {
	var out []TokenTTL
	seen := map[string]bool{}
	for _, part := range strings.Split(list, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		ttl, err := ParseTokenTTL(part)
		if err != nil {
			return nil, err
		}
		if seen[ttl.Text] {
			return nil, fmt.Errorf("%w: token lifetime %q listed twice", service.ErrValidation, ttl.Text)
		}
		seen[ttl.Text] = true
		out = append(out, ttl)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: at least one token lifetime is required", service.ErrValidation)
	}
	return out, nil
}

// NormalizeTokenTTLs returns the list in canonical form ("30D, never" -> "30d,never").
func NormalizeTokenTTLs(list string) (string, error) {
	ttls, err := ParseTokenTTLs(list)
	if err != nil {
		return "", err
	}
	texts := make([]string, len(ttls))
	for i, t := range ttls {
		texts[i] = t.Text
	}
	return strings.Join(texts, ","), nil
}
