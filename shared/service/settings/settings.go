// Package settings is the operator-editable platform configuration store. Each known setting
// has a catalog entry (label, kind, env fallback, default); the effective value is the DB
// override if present, else the env var, else the catalog default. Writes are validated against
// the catalog, so unknown keys are rejected. Secret settings (API keys) are postponed and stay
// env-only — none are in the catalog yet.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Kind tells the admin UI how to render and validate a setting.
type Kind string

const (
	KindString   Kind = "string"
	KindDuration Kind = "duration"
	KindBool     Kind = "bool"
	KindEmail    Kind = "email"
	// KindPercent is a whole number 0..100; an Optional one may be empty (= not set).
	KindPercent Kind = "percent"
	// KindCurrencies is a comma-separated list of ISO-4217 codes, e.g. "USD,ILS".
	KindCurrencies Kind = "currencies"
	// KindChoice is one of the setting's Options.
	KindChoice Kind = "choice"
	// KindInt is a whole number >= 0; an Optional one may be empty (= not set).
	KindInt Kind = "int"
	// KindMoneyList is a comma-separated list of CUR:minor amounts, e.g. "USD:900,ILS:3500" (minor units).
	KindMoneyList Kind = "money_list"
	// KindDomains is a comma-separated list of email domains, e.g. "example.org,mail.test"; may be empty.
	KindDomains Kind = "domains"
	// KindJSON is a JSON document edited by its own screen; such settings are Hidden from the generic list.
	KindJSON Kind = "json"
)

// Setting keys (also the DB primary keys).
const (
	KeyInviteTTLOrg        = "invite.ttl.org"
	KeyInviteTTLSuperadmin = "invite.ttl.superadmin"
	KeySupportEmail        = "support.email"
	KeyURLScreening        = "url.screening"
	KeyURLInternalTargets  = "url.internal_targets"
	KeyShortURLBase        = "shorturl.base"

	// Billing (docs/BILLING.md).
	KeyAnnualDiscount      = "billing.annual_discount_percent"
	KeyMaxCombinedDiscount = "billing.max_combined_discount"
	KeyBillingCurrencies   = "billing.currencies"
	// The geo rules choosing payment providers at checkout (payment.Rules as JSON; empty = the built-in
	// default). Edited in System settings → Payment providers (PUT /billing/provider-rules).
	KeyProviderRules = "billing.provider_rules"

	// Visitor counting period default (docs/CLICK_EVENTS.md, "Visitors").
	KeyVisitorPeriod = "visitors.period"

	// Referral bonus (docs/REFERRALS.md). The bonus formula itself lives in referral_config.
	KeyReferralEnabled         = "referral.enabled"
	KeyReferralMinPayment      = "referral.min_payment"
	KeyReferralMaxValuePercent = "referral.max_value_percent"
	KeyReferralResumeWindow    = "referral.resume_window"
	KeyReferralInviteTTL       = "referral.invite_ttl"
	KeyReferralInvitesPerDay   = "referral.invites_per_day"
	KeyReferralMaxPerMonth     = "referral.max_per_month"
	KeyReferralExtraDisposable = "referral.extra_disposable_domains"
	KeyReferralExtraFreeMail   = "referral.extra_free_mail_domains"

	// Usage meters (docs/USAGE.md): from what share of a limit the meters show Upgrade / Invite a friend.
	KeyUsageNudgeThreshold = "usage.nudge_threshold_pct"

	// Link health monitoring (docs/LINK_HEALTH.md).
	KeyHealthShareMinOrgs  = "health.share_min_orgs"
	KeyHealthHouseMinOrgs  = "health.house_min_orgs"
	KeyHealthHouseInterval = "health.house_interval_minutes"
	KeyHealthURLFactor     = "health.url_interval_factor"
	KeyHealthURLCap        = "health.url_cap_per_host"
)

// Def describes a known setting.
type Def struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Kind    Kind   `json:"kind"`
	Secret  bool   `json:"secret"`
	EnvKey  string `json:"-"`
	Default string `json:"default"`
	Help    string `json:"help,omitempty"`
	// Optional: the value may be empty (not set).
	Optional bool `json:"optional,omitempty"`
	// Options are the allowed values of a KindChoice setting, in display order.
	Options []string `json:"options,omitempty"`
	// Hidden settings have their own screen and endpoint: List leaves them out and the generic
	// PUT /settings/:key refuses them.
	Hidden bool `json:"-"`
}

// Catalog is the fixed set of editable settings.
var Catalog = []Def{
	{Key: KeyInviteTTLOrg, Label: "Organization invitation lifetime", Kind: KindDuration, EnvKey: "INVITE_TTL_ORG", Default: "168h", Help: "How long an organization invite link stays valid (e.g. 168h = 7 days)."},
	{Key: KeyInviteTTLSuperadmin, Label: "Superadmin invitation lifetime", Kind: KindDuration, EnvKey: "INVITE_TTL_SUPERADMIN", Default: "12h", Help: "How long a superadmin invite link stays valid."},
	{Key: KeySupportEmail, Label: "Support / appeal email", Kind: KindEmail, EnvKey: "SUPPORT_EMAIL", Default: "support@lnk.by", Help: "Shown to users when a link is auto-blocked, for appeals."},
	{Key: KeyURLScreening, Label: "URL screening", Kind: KindBool, EnvKey: "URL_SCREENING", Default: "on", Help: "Phishing/malware screening of target URLs at create time."},
	{Key: KeyURLInternalTargets, Label: "Allow internal addresses as link targets", Kind: KindBool, EnvKey: "URL_INTERNAL_TARGETS", Default: "off", Help: "Off: a link must point to the public internet; http://wiki, localhost, *.local, *.internal and private IP addresses are refused as mistakes. On: for a server inside a company network, whose links may lead to its intranet."},
	{Key: KeyShortURLBase, Label: "Short-URL base domain", Kind: KindString, EnvKey: "SHORT_URL_BASE", Default: "", Help: "The domain shown in short links, e.g. lnk.by."},
	{Key: KeyAnnualDiscount, Label: "Annual billing discount, %", Kind: KindPercent, Default: "17", Help: "How much less a year costs than 12 months; 17% is shown as \"2 months free\"."},
	{Key: KeyMaxCombinedDiscount, Label: "Max combined discount, %", Kind: KindPercent, Optional: true, Default: "", Help: "Cap on the total discount when a personal price and a promo code both apply. Empty = no cap."},
	{Key: KeyVisitorPeriod, Label: "Visitor counting period (default)", Kind: KindChoice, Options: []string{"day", "week", "month", "quarter", "year"}, Default: "month", Help: "How long an anonymous visitor code stays the same, for organizations that keep the default. Longer counts unique visitors over longer ranges; shorter links less together. Never longer than an organization's plan allows."},
	{Key: KeyReferralEnabled, Label: "Referral bonus", Kind: KindBool, Default: "on", Help: "Users may invite friends and earn extra capacity when a friend pays. Off: no new invitations, claims or qualifications; earned bonuses keep counting."},
	{Key: KeyReferralMinPayment, Label: "Referral: minimum qualifying payment", Kind: KindMoneyList, Default: "USD:900", Help: "Per currency, in minor units of the monthly equivalent (annual / 12), e.g. USD:900 = $9/month. A currency not listed never qualifies."},
	{Key: KeyReferralMaxValuePercent, Label: "Referral: max bonus value, % of payment", Kind: KindPercent, Default: "37", Help: "The bonus editor refuses a formula whose bonus, priced with the feature prices, is worth more than this share of the invitee's payment."},
	{Key: KeyReferralResumeWindow, Label: "Referral: resume window", Kind: KindDuration, Default: "2160h", Help: "A paused referral whose friend pays again within this time resumes; after it, it ends (2160h = 90 days)."},
	{Key: KeyReferralInviteTTL, Label: "Referral: invitation lifetime", Kind: KindDuration, Default: "720h", Help: "How long an emailed invitation to lnk.by stays valid (720h = 30 days)."},
	{Key: KeyReferralInvitesPerDay, Label: "Referral: invitations per user per day", Kind: KindInt, Default: "20", Help: "Emailed invitations a user may send per day."},
	{Key: KeyReferralMaxPerMonth, Label: "Referral: qualifying referrals per organization per month", Kind: KindInt, Default: "5", Help: "More qualifying referrals than this in a month for one organization wait for a superadmin's review."},
	{Key: KeyReferralExtraDisposable, Label: "Referral: extra disposable email domains", Kind: KindDomains, Optional: true, Default: "", Help: "Added to the built-in list; invitees with these domains don't qualify."},
	{Key: KeyReferralExtraFreeMail, Label: "Referral: extra free-mail domains", Kind: KindDomains, Optional: true, Default: "", Help: "Added to the built-in list of public mail providers (same domain as the referrer is not a colleague there)."},
	{Key: KeyUsageNudgeThreshold, Label: "Usage meters: show Upgrade / Invite a friend from, % used", Kind: KindPercent, Default: "0", Help: "Every usage meter (\"2 of 5 campaigns\") shows the Upgrade and Invite-a-friend buttons once this share of the limit is used. 0 = always; 80 = only when nearly full. A full limit always shows them."},
	{Key: KeyProviderRules, Label: "Payment provider rules", Kind: KindJSON, Optional: true, Hidden: true, Default: "", Help: "Billing country → payment providers, edited in System settings → Payment providers."},
	{Key: KeyHealthShareMinOrgs, Label: "Link health: organizations on a host for free shared monitoring", Kind: KindInt, Default: "3", Help: "When at least this many organizations link to a host that another organization monitors, their links on it are monitored for free (a gift, without a slot). Below it nothing is shared, so no one learns who else links there."},
	{Key: KeyHealthHouseMinOrgs, Label: "Link health: organizations on a host to keep monitoring it on the house", Kind: KindInt, Default: "5", Help: "When the last organization monitoring a host stops, a host this many organizations link to keeps being checked at our cost; a less popular one stops and its free riders are told."},
	{Key: KeyHealthHouseInterval, Label: "Link health: check interval on the house, minutes", Kind: KindInt, Default: "60", Help: "How often a host kept on the house is checked."},
	{Key: KeyHealthURLFactor, Label: "Link health: URL checks every N × the host interval", Kind: KindInt, Default: "4", Help: "Individual link targets (to catch one page going 404) are checked this many times less often than their host."},
	{Key: KeyHealthURLCap, Label: "Link health: URL checks per host per round", Kind: KindInt, Default: "20", Help: "At most this many URLs of one host are checked in one checker round; the rest wait for the next, so a host with many links isn't hammered."},
	{Key: KeyBillingCurrencies, Label: "Billing currencies", Kind: KindCurrencies, Default: "USD", Help: "Currencies offered at checkout, comma-separated (e.g. USD,ILS). A currency is offered only when every plan has a price in it."},
}

// IsHidden reports a setting edited only through its own endpoint.
func IsHidden(key string) bool {
	d, ok := defFor(key)
	return ok && d.Hidden
}

func defFor(key string) (Def, bool) {
	for _, d := range Catalog {
		if d.Key == key {
			return d, true
		}
	}
	return Def{}, false
}

// stored returns the raw DB override for key (not the env/default fallback).
func stored(ctx context.Context, key string) (value string, updatedAt time.Time, found bool, err error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	switch err := conn.QueryRow(ctx, "SELECT value, updated_at FROM platform_setting WHERE key = $1", key).Scan(&value, &updatedAt); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", time.Time{}, false, nil
	case err != nil:
		return "", time.Time{}, false, fmt.Errorf("failed to read setting %q: %w", key, err)
	}
	return value, updatedAt, true, nil
}

// Value returns the effective value for key: DB override, else env var, else catalog default.
// Fail-soft: a DB error degrades to the env/default so configuration never takes the app down.
func Value(ctx context.Context, key string) string {
	d, ok := defFor(key)
	if !ok {
		return ""
	}
	if v, _, found, err := stored(ctx, key); err == nil && found {
		return v
	}
	if d.EnvKey != "" {
		if v := os.Getenv(d.EnvKey); v != "" {
			return v
		}
	}
	return d.Default
}

// Duration returns the effective value parsed as a Go duration, falling back to the default.
func Duration(ctx context.Context, key string) time.Duration {
	if dur, err := time.ParseDuration(Value(ctx, key)); err == nil {
		return dur
	}
	d, _ := defFor(key)
	dur, _ := time.ParseDuration(d.Default)
	return dur
}

// Bool returns the effective value as a boolean ("on"/"true"/"1" are true).
func Bool(ctx context.Context, key string) bool {
	switch strings.ToLower(strings.TrimSpace(Value(ctx, key))) {
	case "on", "true", "1", "yes":
		return true
	default:
		return false
	}
}

func validate(d Def, value string) error {
	switch d.Kind {
	case KindDuration:
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("%w: %q is not a valid duration (e.g. 12h, 168h)", service.ErrValidation, value)
		}
	case KindBool:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "on", "off", "true", "false", "1", "0", "yes", "no":
		default:
			return fmt.Errorf("%w: expected on/off", service.ErrValidation)
		}
	case KindPercent:
		v := strings.TrimSpace(value)
		if v == "" && d.Optional {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return fmt.Errorf("%w: expected a whole percent between 0 and 100", service.ErrValidation)
		}
	case KindCurrencies:
		codes := Currencies(value)
		if len(codes) == 0 {
			return fmt.Errorf("%w: at least one currency is required", service.ErrValidation)
		}
		for _, c := range strings.Split(value, ",") {
			c = strings.ToUpper(strings.TrimSpace(c))
			if c != "" && !currencyRe.MatchString(c) {
				return fmt.Errorf("%w: %q is not a currency code (e.g. USD)", service.ErrValidation, c)
			}
		}
	case KindChoice:
		ok := false
		for _, o := range d.Options {
			ok = ok || value == o
		}
		if !ok {
			return fmt.Errorf("%w: expected one of %s", service.ErrValidation, strings.Join(d.Options, ", "))
		}
	case KindInt:
		v := strings.TrimSpace(value)
		if v == "" && d.Optional {
			return nil
		}
		if n, err := strconv.Atoi(v); err != nil || n < 0 {
			return fmt.Errorf("%w: expected a whole number >= 0", service.ErrValidation)
		}
	case KindMoneyList:
		if _, err := ParseMoneyList(value); err != nil {
			return err
		}
	case KindDomains:
		for _, x := range strings.Split(value, ",") {
			x = strings.TrimSpace(x)
			if x != "" && !domainRe.MatchString(strings.ToLower(x)) {
				return fmt.Errorf("%w: %q is not a domain (e.g. example.org)", service.ErrValidation, x)
			}
		}
	case KindJSON:
		if strings.TrimSpace(value) == "" && d.Optional {
			return nil
		}
		if !json.Valid([]byte(value)) {
			return fmt.Errorf("%w: expected a JSON document", service.ErrValidation)
		}
	case KindEmail:
		if _, err := mail.ParseAddress(value); err != nil {
			return fmt.Errorf("%w: %q is not a valid email", service.ErrValidation, value)
		}
	}
	return nil
}

// Int returns the effective value as an int; ok=false when it is empty or not a number.
func Int(ctx context.Context, key string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(Value(ctx, key)))
	return n, err == nil
}

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

var domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// ParseMoneyList parses "USD:900,ILS:3500" into currency -> minor units. Empty is an empty map.
func ParseMoneyList(value string) (map[string]int64, error) {
	out := map[string]int64{}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cur, amt, ok := strings.Cut(part, ":")
		cur = strings.ToUpper(strings.TrimSpace(cur))
		n, err := strconv.ParseInt(strings.TrimSpace(amt), 10, 64)
		if !ok || !currencyRe.MatchString(cur) || err != nil || n < 0 {
			return nil, fmt.Errorf("%w: %q: expected CUR:amount in minor units, e.g. USD:900", service.ErrValidation, part)
		}
		out[cur] = n
	}
	return out, nil
}

// Domains parses a comma-separated domain list (lower-cased, blanks dropped).
func Domains(value string) []string {
	out := []string{}
	for _, x := range strings.Split(value, ",") {
		if x = strings.ToLower(strings.TrimSpace(x)); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// Currencies parses a comma-separated currency list: upper-cased, de-duplicated, invalid codes dropped.
func Currencies(value string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, c := range strings.Split(value, ",") {
		c = strings.ToUpper(strings.TrimSpace(c))
		if currencyRe.MatchString(c) && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// Set upserts a setting after validating it against the catalog (unknown keys rejected).
func Set(ctx context.Context, key, value string, updatedBy uuid.UUID) error {
	d, ok := defFor(key)
	if !ok {
		return fmt.Errorf("%w: unknown setting %q", service.ErrValidation, key)
	}
	if err := validate(d, value); err != nil {
		return err
	}

	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	// Store NULL rather than the zero UUID when the updater is unknown (satisfies the FK).
	var by any
	if updatedBy != uuid.Nil {
		by = updatedBy
	}
	_, err = conn.Exec(ctx,
		`INSERT INTO platform_setting (key, value, is_secret, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, now())
		 ON CONFLICT (key) DO UPDATE SET value = $2, updated_by = $4, updated_at = now()`,
		key, value, d.Secret, by)
	if err != nil {
		return fmt.Errorf("failed to save setting %q: %w", key, err)
	}
	return nil
}

// Item is a catalog entry plus its current effective value, for the admin UI. A secret value is
// masked to a fingerprint and never returned in full.
type Item struct {
	Def
	Value     string     `json:"value"`
	Source    string     `json:"source"` // "db" | "env" | "default"
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
}

// List returns every catalog setting with its effective value and source (secrets masked).
func List(ctx context.Context) ([]Item, error) {
	out := make([]Item, 0, len(Catalog))
	for _, d := range Catalog {
		if d.Hidden {
			continue
		}
		it := Item{Def: d, Source: "default", Value: d.Default}
		if v, at, found, err := stored(ctx, d.Key); err != nil {
			return nil, err
		} else if found {
			it.Value, it.Source = v, "db"
			t := at
			it.UpdatedAt = &t
		} else if d.EnvKey != "" && os.Getenv(d.EnvKey) != "" {
			it.Value, it.Source = os.Getenv(d.EnvKey), "env"
		}
		if d.Secret {
			it.Value = mask(it.Value)
		}
		out = append(out, it)
	}
	return out, nil
}

// mask reduces a secret to a short fingerprint (last 4 chars) — never the full value.
func mask(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "••••"
	}
	return "••" + s[len(s)-4:]
}
