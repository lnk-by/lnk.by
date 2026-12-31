package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/settings"
)

// Payment providers at checkout (docs/BILLING.md, "Payment providers"): the geo rules map the customer's
// billing country to the providers offered; the customer picks one when more than one is.

// ProviderRules returns the geo rules: the stored setting, or payment.DefaultRules when it is absent.
// A stored value that no longer parses (a provider name removed from the code) falls back to the default
// with a warning, so checkout keeps working.
func ProviderRules(ctx context.Context) payment.Rules {
	r, err := payment.ParseRules(settings.Value(ctx, settings.KeyProviderRules))
	if err != nil {
		slog.Warn("billing: the stored payment provider rules are invalid; using the default", "error", err)
		return payment.DefaultRules()
	}
	return r
}

// SetProviderRules validates and stores the geo rules (superadmin).
func SetProviderRules(ctx context.Context, r payment.Rules, by uuid.UUID) (payment.Rules, error) {
	n, err := r.Normalize()
	if err != nil {
		return payment.Rules{}, fmt.Errorf("%w: %s", service.ErrValidation, err.Error())
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return payment.Rules{}, err
	}
	if err := settings.Set(ctx, settings.KeyProviderRules, string(raw), by); err != nil {
		return payment.Rules{}, err
	}
	return n, nil
}

// PaymentOption is a provider offered at checkout.
type PaymentOption struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName"`
	Methods     []string `json:"methods"`
	Test        bool     `json:"test"`
}

// PaymentOptions returns the configured providers offered to a billing country, most preferred first.
// Empty when none is (a live deployment with nothing configured for it).
func PaymentOptions(ctx context.Context, country string) ([]PaymentOption, error) {
	reg, err := Registry()
	if err != nil {
		return nil, err
	}
	out := []PaymentOption{}
	for _, name := range ProviderRules(ctx).For(country, reg) {
		p, _ := reg.Get(name)
		st, _ := reg.Status(name)
		out = append(out, PaymentOption{Name: name, DisplayName: st.DisplayName, Methods: st.Methods, Test: p.Test()})
	}
	return out, nil
}

// ErrNoProvider: no payment provider is configured for the billing country.
var ErrNoProvider = fmt.Errorf("%w: payments are not available for this billing country yet; contact support", service.ErrConflict)

// checkoutProvider picks the provider of a new subscription: the requested one, which must be offered to
// the billing country, or the first offered when none is requested.
func checkoutProvider(ctx context.Context, country, requested string) (payment.Provider, error) {
	opts, err := PaymentOptions(ctx, country)
	if err != nil {
		return nil, err
	}
	if len(opts) == 0 {
		return nil, ErrNoProvider
	}
	name := opts[0].Name
	if requested != "" {
		name = ""
		for _, o := range opts {
			if o.Name == requested {
				name = o.Name
			}
		}
		if name == "" {
			return nil, fmt.Errorf("%w: the payment provider %q is not offered for billing country %s", service.ErrValidation, requested, country)
		}
	}
	return providerFor(name)
}

// syncProviderSchedule tells a provider with its own billing schedule (payment.ScheduleSyncer) the
// organization's next renewal date, or that the subscription ended, so it never bills on its own. Called
// after the change is committed; errors are logged (the next sync retries).
func syncProviderSchedule(ctx context.Context, orgID uuid.UUID) {
	if orgID == uuid.Nil {
		return
	}
	sub, err := GetSubscription(context.WithoutCancel(ctx), orgID)
	if err != nil || sub == nil || sub.ProviderRef == nil || *sub.ProviderRef == "" {
		return
	}
	reg, err := Registry()
	if err != nil {
		return
	}
	p, ok := reg.Get(sub.Provider)
	if !ok {
		return
	}
	syncer, ok := p.(payment.ScheduleSyncer)
	if !ok {
		return
	}
	var next *time.Time
	if sub.Live() {
		end := sub.PeriodEnd
		next = &end
	}
	if err := syncer.SyncSchedule(context.WithoutCancel(ctx), *sub.ProviderRef, next); err != nil {
		slog.Warn("billing: couldn't sync the provider's billing schedule", "provider", sub.Provider, "org", orgID, "error", err)
	}
}

// LogProviderSetup logs the configured providers at startup and warns about geo rules that resolve to
// nothing configured: such checkouts fall back to the default list, PAYMENT_PROVIDER, or (not live) the
// fake provider; on a live deployment a country with nothing configured can't check out.
func LogProviderSetup(ctx context.Context) {
	reg, err := Registry()
	if err != nil {
		return
	}
	for _, s := range reg.Statuses() {
		if s.Configured {
			slog.Info("payment provider configured", "provider", s.Name, "test", s.Test, "default", s.Default)
			if s.Test {
				slog.Warn("payment provider moves no real money (test payments)", "provider", s.Name)
			}
		}
	}
	rules := ProviderRules(ctx)
	configured := func(list []string) bool {
		for _, n := range list {
			if _, ok := reg.Get(n); ok {
				return true
			}
		}
		return false
	}
	for _, r := range rules.Rules {
		if !configured(r.Providers) {
			slog.Warn("payment provider rule has no configured provider; its customers get the default list", "country", r.Country, "providers", r.Providers)
		}
	}
	if !configured(rules.Default) {
		slog.Warn("the default payment provider list has no configured provider; checkouts fall back to PAYMENT_PROVIDER", "default", rules.Default, "paymentProvider", reg.DefaultName())
		if payment.Live() {
			if _, err := reg.Default(); err != nil {
				slog.Warn("billing is live but no payment provider can take checkouts", "error", err)
			}
		}
	}
}
