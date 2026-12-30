package payment

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// described is a provider that names itself (Describer).
type described struct{ stub }

func (described) DisplayName() string { return "Own name" }
func (described) Methods() []string   { return []string{"Wire"} }

func TestRegistryAccessors(t *testing.T) {
	var nilReg *Registry
	_, ok := nilReg.Get("fake")
	assert.False(t, ok, "a nil registry has nothing")
	assert.Equal(t, "", nilReg.DefaultName())
	assert.Equal(t, []string{}, nilReg.Configured())
	_, err := nilReg.Default()
	assert.ErrorContains(t, err, "set PAYMENT_PROVIDER")
	assert.NotEmpty(t, nilReg.Statuses(), "known providers are still listed")
	for _, s := range nilReg.Statuses() {
		assert.False(t, s.Default)
		assert.NotNil(t, s.Methods)
	}

	r := NewRegistry("", stub{name: "Paddle"}, Fake{})
	assert.Equal(t, "Paddle", r.DefaultName(), "no default given: the first provider")
	p, ok := r.Get("  PADDLE ")
	require.True(t, ok, "names are case- and space-insensitive")
	assert.Equal(t, "Paddle", p.Name())

	r = NewRegistry("paddle", Fake{})
	_, err = r.Default()
	assert.ErrorContains(t, err, `"paddle" is not configured`)
	_, ok = r.Status("nosuch")
	assert.False(t, ok)

	// With: a copy with the provider added; the original is unchanged
	c := r.With(described{stub{name: "paddle"}}, false)
	d, err := c.Default()
	require.NoError(t, err)
	assert.Equal(t, "paddle", d.Name())
	assert.Equal(t, []string{FakeName}, r.Configured(), "the original registry is untouched")
	assert.Equal(t, []string{FakeName, "paddle"}, c.Configured())
	st, ok := c.Status("paddle")
	require.True(t, ok)
	assert.Equal(t, Info{DisplayName: "Own name", Methods: []string{"Wire"}}, st.Info, "a Describer's own description wins")
	assert.True(t, st.Default)

	c2 := c.With(stub{name: "cardcom"}, true)
	assert.Equal(t, "cardcom", c2.DefaultName(), "def=true moves the default")
	assert.Equal(t, "paddle", c.DefaultName())

	empty := &Registry{providers: map[string]Provider{}, statuses: map[string]ProviderStatus{}}
	assert.Equal(t, "tranzila", empty.With(stub{name: "tranzila"}, false).DefaultName(), "the first provider becomes the default")
}

func TestDescribeAndInfo(t *testing.T) {
	assert.Equal(t, Info{DisplayName: "nosuch-provider", Methods: []string{}}, InfoOf("nosuch-provider"), "unknown: its name and no methods")
	Describe("Test-Described", Info{DisplayName: "Described", Methods: []string{"Card"}})
	t.Cleanup(func() {
		infoMu.Lock()
		delete(infos, "test-described")
		infoMu.Unlock()
	})
	assert.Equal(t, "Described", InfoOf("test-described").DisplayName, "stored lower-case")
	assert.Contains(t, Names(), "test-described", "a described provider is known before it is built")
	st, ok := NewRegistry(FakeName, Fake{}).Status("test-described")
	require.True(t, ok)
	assert.Equal(t, "not built into this server", st.Note)
	assert.False(t, st.Configured)

	// a described provider name is valid in the rules even if not built into this binary
	_, err := Rules{Default: []string{"test-described"}}.Normalize()
	assert.NoError(t, err)
}

func TestRulesEdges(t *testing.T) {
	t.Setenv("BILLING_LIVE", "")

	r, err := ParseRules(`{"rules":[{"country":"us","providers":["paypal",""," "]}],"default":["Paddle"]}`)
	require.NoError(t, err)
	assert.Equal(t, Rules{Rules: []Rule{{Country: "US", Providers: []string{"paypal"}}}, Default: []string{"paddle"}}, r, "blank names are dropped")

	_, err = ParseRules(`{"rules":[],"default":["nosuch"]}`)
	assert.ErrorContains(t, err, "default: unknown payment provider")
	_, err = ParseRules(`{"rules":[],"default":["paddle","PADDLE"]}`)
	assert.ErrorContains(t, err, "listed twice")
	_, err = ParseRules(`{"rules":[{"country":"US","providers":[""]}]}`)
	assert.ErrorContains(t, err, "choose at least one")

	n, err := Rules{}.Normalize()
	require.NoError(t, err)
	assert.Equal(t, []Rule{}, n.Rules, "never nil (the API answers [])")
	assert.Equal(t, []string{}, n.Default)

	c, ok := NormalizeCountry(" de ")
	assert.True(t, ok)
	assert.Equal(t, "DE", c)
	for _, bad := range []string{"", "D", "DEU", "1A", "é"} {
		_, ok := NormalizeCountry(bad)
		assert.False(t, ok, bad)
	}

	// nothing of the rule, the default list or PAYMENT_PROVIDER is configured: the fake provider, when
	// it is (development)
	reg := NewRegistry("paypal", Fake{})
	rules := Rules{Rules: []Rule{{Country: "IL", Providers: []string{"cardcom"}}}, Default: []string{"paddle"}}
	assert.Equal(t, []string{FakeName}, rules.For("IL", reg))
	assert.Equal(t, []string{FakeName}, rules.For("", reg), "no country: the default chain")

	// and nothing at all
	reg = NewRegistry("paypal", stub{name: "tranzila"})
	assert.Equal(t, []string{}, rules.For("IL", reg))

	// the country's rule wins over the default list, order kept
	reg = NewRegistry(FakeName, Fake{}, stub{name: "paddle"}, stub{name: "cardcom"}, stub{name: "paypal"})
	rules.Rules[0].Providers = []string{"paypal", "nosuch-configured", "cardcom"}
	assert.Equal(t, []string{"paypal", "cardcom"}, rules.For("il", reg))
}

func TestBuildRegistryLiveRefusesFakeStatus(t *testing.T) {
	t.Setenv("BILLING_LIVE", "true")
	t.Setenv("PAYMENT_PROVIDER", "paddle")
	withFactories(t, map[string]Factory{
		FakeName: func() (Provider, error) { return Fake{}, nil },
		"paddle": func() (Provider, error) { return stub{name: "paddle"}, nil },
		"paypal": func() (Provider, error) { return nil, errors.New("PAYPAL_CLIENT_SECRET is required") },
	})
	_, err := BuildRegistry()
	assert.ErrorContains(t, err, `payment provider "paypal"`, "a misconfigured provider fails startup even when it isn't the default")

	withFactories(t, map[string]Factory{
		FakeName: func() (Provider, error) { return Fake{}, nil },
		"paddle": func() (Provider, error) { return stub{name: "paddle"}, nil },
	})
	r, err := BuildRegistry()
	require.NoError(t, err)
	st, ok := r.Status(FakeName)
	require.True(t, ok)
	assert.Equal(t, "off when BILLING_LIVE=true", st.Note)
	assert.False(t, st.Configured)
	assert.True(t, st.Test)
}
