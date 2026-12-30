package billing

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/payment"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/settings"
)

// recordingProvider is the fake provider under another name that records the checkout requests it gets.
type recordingProvider struct {
	payment.Fake
	name string
	reqs *[]payment.CheckoutRequest
}

func (r recordingProvider) Name() string { return r.name }
func (r recordingProvider) StartCheckout(ctx context.Context, req payment.CheckoutRequest) (payment.Checkout, error) {
	*r.reqs = append(*r.reqs, req)
	return r.Fake.StartCheckout(ctx, req)
}

// withRegistry swaps the configured providers for the test.
func withRegistry(t *testing.T, r *payment.Registry) {
	t.Helper()
	saved, err := Registry()
	require.NoError(t, err)
	UseRegistry(r)
	t.Cleanup(func() { UseRegistry(saved) })
}

// withRules stores the geo rules for the test and removes them after it.
func withRules(t *testing.T, r payment.Rules) {
	t.Helper()
	_, err := SetProviderRules(context.Background(), r, uuid.Nil)
	require.NoError(t, err)
	t.Cleanup(func() { clearRules(t) })
}

func clearRules(t *testing.T) {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), "DELETE FROM platform_setting WHERE key = $1", settings.KeyProviderRules)
	require.NoError(t, err)
}

func TestProviderRulesStoredAndRead(t *testing.T) {
	ctx := context.Background()
	clearRules(t)
	assert.Equal(t, payment.DefaultRules(), ProviderRules(ctx), "nothing stored: the built-in default")

	n, err := SetProviderRules(ctx, payment.Rules{Rules: []payment.Rule{{Country: "de", Providers: []string{"PayPal"}}}, Default: []string{"paddle"}}, uuid.Nil)
	require.NoError(t, err)
	t.Cleanup(func() { clearRules(t) })
	want := payment.Rules{Rules: []payment.Rule{{Country: "DE", Providers: []string{"paypal"}}}, Default: []string{"paddle"}}
	assert.Equal(t, want, n, "normalized")
	assert.Equal(t, want, ProviderRules(ctx), "and stored normalized")

	_, err = SetProviderRules(ctx, payment.Rules{Rules: []payment.Rule{{Country: "Germany", Providers: []string{"paypal"}}}}, uuid.Nil)
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.Equal(t, want, ProviderRules(ctx), "a refused change keeps the stored rules")

	// a stored value that no longer validates (e.g. a provider removed from the code): the default, so
	// checkout keeps working
	require.NoError(t, settings.Set(ctx, settings.KeyProviderRules, `{"rules":[{"country":"DE","providers":["gone"]}],"default":[]}`, uuid.Nil))
	assert.Equal(t, payment.DefaultRules(), ProviderRules(ctx))
}

func TestPaymentOptionsFollowTheRules(t *testing.T) {
	ctx := context.Background()
	withRegistry(t, payment.NewRegistry(payment.FakeName, payment.Fake{}, stubProvider{name: "paypal"}, stubProvider{name: "cardcom"}))
	withRules(t, payment.Rules{Rules: []payment.Rule{{Country: "IL", Providers: []string{"cardcom", "tranzila", "paypal"}}}, Default: []string{"paddle"}})

	opts, err := PaymentOptions(ctx, "IL")
	require.NoError(t, err)
	require.Len(t, opts, 2, "tranzila is not configured")
	assert.Equal(t, PaymentOption{Name: "cardcom", DisplayName: "Cardcom", Methods: []string{"Card", "Bit", "Apple Pay", "Google Pay"}, Test: true}, opts[0])
	assert.Equal(t, "paypal", opts[1].Name)

	opts, err = PaymentOptions(ctx, "US")
	require.NoError(t, err)
	require.Len(t, opts, 1)
	assert.Equal(t, payment.FakeName, opts[0].Name, "paddle not configured: the default provider")

	// checkout: the requested provider among those offered, or the first
	p, err := checkoutProvider(ctx, "IL", "paypal")
	require.NoError(t, err)
	assert.Equal(t, "paypal", p.Name())
	p, err = checkoutProvider(ctx, "IL", "")
	require.NoError(t, err)
	assert.Equal(t, "cardcom", p.Name())
	_, err = checkoutProvider(ctx, "US", "paypal")
	assert.ErrorIs(t, err, service.ErrValidation, "paypal is configured but not offered outside Israel")
}

func TestNoProviderForTheCountry(t *testing.T) {
	t.Setenv("BILLING_LIVE", "true")
	withRegistry(t, payment.NewRegistry("paddle", stubProvider{name: "cardcom"}))
	withRules(t, payment.Rules{Rules: []payment.Rule{{Country: "IL", Providers: []string{"cardcom"}}}, Default: []string{"paddle"}})

	_, err := checkoutProvider(context.Background(), "US", "")
	assert.ErrorIs(t, err, ErrNoProvider)
	assert.ErrorIs(t, err, service.ErrConflict)

	_, err = Checkout(context.Background(), CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month, BillingCountry: "US"}, t0)
	assert.ErrorIs(t, err, ErrNoProvider)

	LogProviderSetup(context.Background()) // warns (live, a country with nothing configured); must not fail
}

func TestCheckoutCountryAndProviderRequest(t *testing.T) {
	ctx := context.Background()
	var reqs []payment.CheckoutRequest
	rec := recordingProvider{name: "paypal", reqs: &reqs}
	withRegistry(t, payment.NewRegistry(payment.FakeName, payment.Fake{}, rec))
	withRules(t, payment.Rules{Rules: []payment.Rule{{Country: "FR", Providers: []string{"paypal"}}}, Default: []string{payment.FakeName}})

	// the billing country wins over the organization's expected country
	org := newOrg(t)
	res, err := Checkout(ctx, CheckoutInput{OrgID: org, Plan: 1, Currency: "USD", Period: Year, BillingCountry: "fr", Country: "DE",
		AppBaseURL: "https://app.example", APIBaseURL: "https://api.example/", Language: "fr", Email: "a@b.test",
		SuccessURL: "https://app.example/ok", CancelURL: "https://app.example/no"}, t0)
	require.NoError(t, err)
	require.Len(t, reqs, 1)
	r := reqs[0]
	assert.Equal(t, *res.PaymentID, r.PaymentID)
	assert.Equal(t, "FR", r.Country)
	assert.Equal(t, "https://api.example/billing/webhook/paypal", r.WebhookURL)
	assert.Equal(t, "https://app.example", r.AppBaseURL)
	assert.Equal(t, "year", r.Period)
	assert.Equal(t, "fr", r.Language)
	assert.Equal(t, "paypal", paymentByID(t, *res.PaymentID).Provider)

	// no billing country: the organization's country picks the providers
	res, err = Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month, Country: "fr"}, t0)
	require.NoError(t, err)
	require.Len(t, reqs, 2)
	assert.Equal(t, "FR", reqs[1].Country)
	assert.Equal(t, "", reqs[1].WebhookURL, "the API's address unknown: no webhook URL")

	// no country at all (an API client): the default list
	res, err = Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month}, t0)
	require.NoError(t, err)
	assert.Equal(t, payment.FakeName, paymentByID(t, *res.PaymentID).Provider)
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: *res.PaymentID, ProviderRef: "x"}, t0))

	_, err = Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month, BillingCountry: "France"}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	_, err = Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month, Country: "X1"}, t0)
	assert.ErrorIs(t, err, service.ErrValidation, "an invalid organization country is refused too")
}

func TestHandleEventEdges(t *testing.T) {
	ctx := context.Background()
	err := HandleEvent(ctx, payment.Event{Type: payment.CheckoutSucceeded, PaymentID: uuid.Must(uuid.NewV4())}, t0)
	assert.ErrorIs(t, err, service.ErrNotFound, "a payment not found (yet): the provider retries")

	// a refund failure reported for a payment that is not a refund
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	var initial Payment
	for _, x := range payments(t, org) {
		if x.Kind == KindInitial {
			initial = x
		}
	}
	err = HandleEvent(ctx, payment.Event{Type: payment.RefundFailed, PaymentID: initial.ID}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.Equal(t, "succeeded", paymentByID(t, initial.ID).Status, "nothing changed")

	// an unknown event type on a pending payment
	res, err := Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month}, t0)
	require.NoError(t, err)
	err = HandleEvent(ctx, payment.Event{Type: "bogus", PaymentID: *res.PaymentID}, t0)
	assert.ErrorIs(t, err, service.ErrValidation)
	assert.Equal(t, "pending", paymentByID(t, *res.PaymentID).Status, "rolled back")

	// the refund's failure message defaults to a generic one
	r, err := Refund(ctx, RefundInput{PaymentID: initial.ID, Reason: "test"})
	require.NoError(t, err)
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.RefundFailed, PaymentID: r.Refund.ID}, t0))
	p := paymentByID(t, r.Refund.ID)
	assert.Equal(t, "failed", p.Status)
	require.NotNil(t, p.Message)
	assert.Equal(t, "the payment provider reported that this refund failed", *p.Message)
}

func TestExpireCheckoutsOnlyFirstPayments(t *testing.T) {
	ctx := context.Background()
	// a renewal charge pending for days is not a checkout: left alone
	org := newOrg(t)
	subscribe(t, org, 1, Month, t0)
	renewal := renewPending(t, org, func() *Subscription { return mustSub(t, org) })

	fresh, err := Checkout(ctx, CheckoutInput{OrgID: newOrg(t), Plan: 1, Currency: "USD", Period: Month}, t0)
	require.NoError(t, err)

	n, err := ExpireCheckouts(ctx, time.Now().Add(CheckoutExpiry+time.Hour))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, n, int64(1))
	assert.Equal(t, "pending", paymentByID(t, renewal.ID).Status)
	assert.Equal(t, "failed", paymentByID(t, *fresh.PaymentID).Status)

	n, err = ExpireCheckouts(ctx, time.Now().Add(CheckoutExpiry+time.Hour))
	require.NoError(t, err)
	assert.Equal(t, int64(0), n, "already expired: nothing more")

	// a failure reported after the expiry changes nothing either
	require.NoError(t, HandleEvent(ctx, payment.Event{Type: payment.CheckoutFailed, PaymentID: *fresh.PaymentID, Message: "late"}, t0))
	assert.Equal(t, CheckoutExpiredMessage, *paymentByID(t, *fresh.PaymentID).Message)
}

func TestExpireNowNeedsASubscription(t *testing.T) {
	_, err := ExpireNow(context.Background(), newOrg(t), t0)
	assert.ErrorIs(t, err, service.ErrNotFound)
}

func TestWebhookURL(t *testing.T) {
	assert.Equal(t, "", webhookURL("", "paddle"))
	assert.Equal(t, "https://api.example/billing/webhook/paddle", webhookURL("https://api.example//", "paddle"))
}

// namedSyncer is syncingProvider under another name.
type namedSyncer struct {
	syncingProvider
	name string
}

func (n namedSyncer) Name() string { return n.name }

func TestScheduleSyncSkipsUnconfiguredProvider(t *testing.T) {
	var calls []*time.Time
	org := newOrg(t)
	sub := subscribe(t, org, 1, Month, t0)
	require.NotNil(t, sub.ProviderRef)
	// the subscription's provider (fake) is no longer configured: nothing to sync, no panic
	withRegistry(t, payment.NewRegistry("other", namedSyncer{syncingProvider{calls: &calls}, "other"}))
	syncProviderSchedule(context.Background(), org)
	syncProviderSchedule(context.Background(), uuid.Nil)
	assert.Empty(t, calls)
}

func TestLogProviderSetupDevelopment(t *testing.T) {
	t.Setenv("BILLING_LIVE", "")
	clearRules(t)
	LogProviderSetup(context.Background()) // only the fake provider: warnings, no failure
}
