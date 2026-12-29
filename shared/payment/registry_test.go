package payment

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stub is a provider for registry tests: real or test money by its test flag.
type stub struct {
	Fake
	name string
	test bool
}

func (s stub) Name() string { return s.name }
func (s stub) Test() bool   { return s.test }

// withFactories swaps the registered factories for the duration of a test.
func withFactories(t *testing.T, fs map[string]Factory) {
	t.Helper()
	mu.Lock()
	saved := factories
	factories = fs
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		factories = saved
		mu.Unlock()
	})
}

func TestBuildRegistry(t *testing.T) {
	fake := func() (Provider, error) { return Fake{}, nil }
	off := func() (Provider, error) { return nil, ErrNotConfigured }
	t.Setenv("BILLING_LIVE", "")
	t.Setenv("PAYMENT_PROVIDER", "")

	withFactories(t, map[string]Factory{
		FakeName: fake,
		"paddle": func() (Provider, error) { return stub{name: "paddle", test: true}, nil },
		"paypal": off,
	})
	r, err := BuildRegistry()
	require.NoError(t, err)
	assert.Equal(t, []string{FakeName, "paddle"}, r.Configured())
	assert.Equal(t, FakeName, r.DefaultName(), "empty PAYMENT_PROVIDER = fake when not live")
	st, ok := r.Status("paypal")
	require.True(t, ok)
	assert.False(t, st.Configured)
	assert.Equal(t, "not configured", st.Note)
	st, _ = r.Status("cardcom")
	assert.Equal(t, "not built into this server", st.Note, "described but not registered")
	st, _ = r.Status("paddle")
	assert.True(t, st.Configured)
	assert.Equal(t, "Paddle", st.DisplayName)

	// a misconfigured provider fails startup
	withFactories(t, map[string]Factory{FakeName: fake, "paddle": func() (Provider, error) { return nil, errors.New("PADDLE_ENVIRONMENT must be sandbox or production") }})
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "PADDLE_ENVIRONMENT")

	// PAYMENT_PROVIDER must be configured
	withFactories(t, map[string]Factory{FakeName: fake, "paypal": off})
	t.Setenv("PAYMENT_PROVIDER", "paypal")
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "not configured")
	t.Setenv("PAYMENT_PROVIDER", "nosuch")
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "unknown PAYMENT_PROVIDER")

	// live: fake off, sandbox providers refused, a live default required
	t.Setenv("BILLING_LIVE", "true")
	t.Setenv("PAYMENT_PROVIDER", "")
	withFactories(t, map[string]Factory{FakeName: fake, "paddle": func() (Provider, error) { return stub{name: "paddle"}, nil }})
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "set PAYMENT_PROVIDER")
	t.Setenv("PAYMENT_PROVIDER", "paddle")
	r, err = BuildRegistry()
	require.NoError(t, err)
	assert.Equal(t, []string{"paddle"}, r.Configured(), "no fake when live")
	t.Setenv("PAYMENT_PROVIDER", FakeName)
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "BILLING_LIVE")
	t.Setenv("PAYMENT_PROVIDER", "paddle")
	withFactories(t, map[string]Factory{FakeName: fake, "paddle": func() (Provider, error) { return stub{name: "paddle", test: true}, nil }})
	_, err = BuildRegistry()
	assert.ErrorContains(t, err, "sandbox")
}

func TestRules(t *testing.T) {
	t.Setenv("BILLING_LIVE", "")
	r, err := ParseRules("")
	require.NoError(t, err)
	assert.Equal(t, DefaultRules(), r)

	n, err := Rules{Rules: []Rule{{Country: " il ", Providers: []string{"Cardcom", "paypal"}}}, Default: []string{"PADDLE"}}.Normalize()
	require.NoError(t, err)
	assert.Equal(t, Rules{Rules: []Rule{{Country: "IL", Providers: []string{"cardcom", "paypal"}}}, Default: []string{"paddle"}}, n)

	for _, bad := range []Rules{
		{Rules: []Rule{{Country: "ISR", Providers: []string{"paypal"}}}},
		{Rules: []Rule{{Country: "IL", Providers: []string{"paypal"}}, {Country: "il", Providers: []string{"paypal"}}}},
		{Rules: []Rule{{Country: "IL", Providers: []string{"nosuch"}}}},
		{Rules: []Rule{{Country: "IL", Providers: []string{"paypal", "paypal"}}}},
		{Rules: []Rule{{Country: "IL", Providers: []string{}}}},
	} {
		_, err := bad.Normalize()
		assert.Error(t, err, "%+v", bad)
	}
	_, err = ParseRules("{")
	assert.Error(t, err)

	reg := NewRegistry(FakeName, Fake{}, stub{name: "tranzila"}, stub{name: "paddle"})
	rules := DefaultRules()
	assert.Equal(t, []string{"tranzila"}, rules.For("il", reg), "only configured providers, in the rule's order")
	assert.Equal(t, []string{"paddle"}, rules.For("DE", reg), "no rule: the default list")

	reg = NewRegistry(FakeName, Fake{}, stub{name: "paddle"})
	assert.Equal(t, []string{"paddle"}, rules.For("IL", reg), "nothing of the rule configured: the default list")

	reg = NewRegistry(FakeName, Fake{})
	assert.Equal(t, []string{FakeName}, rules.For("IL", reg), "nothing configured: the default provider")

	t.Setenv("BILLING_LIVE", "true")
	reg = NewRegistry("paypal", stub{name: "cardcom"})
	assert.Equal(t, []string{}, rules.For("US", reg), "live and nothing usable: no provider")
	assert.Equal(t, []string{"cardcom"}, rules.For("IL", reg))
}

func TestMaskRef(t *testing.T) {
	assert.Equal(t, "txn_01h04vsbhqc62t8hmd4z3b578c", MaskRef("txn_01h04vsbhqc62t8hmd4z3b578c"), "an id is shown")
	assert.Equal(t, "sub_01", MaskRef("sub_01"))
	assert.Equal(t, "saved card …1226", MaskRef("t=4580abcdef&e=1226"), "a token in a query string is hidden")
	assert.Equal(t, "saved card …c_99", MaskRef("vault:abc|capture:c_99"))
	assert.Nil(t, MaskRefPtr(nil))
}
