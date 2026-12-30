package settings

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

// Every catalog entry's default must pass its own validation — otherwise a fresh install would show
// values the admin UI then refuses to save back.
func TestCatalogDefaultsAreValid(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Catalog {
		assert.False(t, seen[d.Key], "duplicate catalog key %q", d.Key)
		seen[d.Key] = true
		if d.Default == "" && (d.Kind == KindString || d.Optional) {
			continue
		}
		assert.NoError(t, validate(d, d.Default), "default of %q", d.Key)
	}
}

func TestValidateByKind(t *testing.T) {
	def := func(key string) Def {
		d, ok := defFor(key)
		require.True(t, ok, key)
		return d
	}
	cases := []struct {
		key   string
		value string
		ok    bool
	}{
		{KeyInviteTTLOrg, "36h", true},
		{KeyInviteTTLOrg, "1d", false}, // Go durations have no day unit
		{KeyURLScreening, " OFF ", true},
		{KeyURLScreening, "yes", true},
		{KeyURLScreening, "maybe", false},
		{KeyAnnualDiscount, "0", true},
		{KeyAnnualDiscount, "100", true},
		{KeyAnnualDiscount, "101", false},
		{KeyAnnualDiscount, "-1", false},
		{KeyAnnualDiscount, "12.5", false},
		{KeyAnnualDiscount, "", false}, // required percent
		{KeyMaxCombinedDiscount, "", true},
		{KeyMaxCombinedDiscount, "  ", true}, // optional: blank = not set
		{KeyMaxCombinedDiscount, "50", true},
		{KeyBillingCurrencies, "usd, ils", true},
		{KeyBillingCurrencies, "", false},
		{KeyBillingCurrencies, "US", false},
		{KeyBillingCurrencies, "USD,DOLLARS", false}, // one bad code fails the whole list
		{KeyVisitorPeriod, "week", true},
		{KeyVisitorPeriod, "Week", false}, // choices are exact
		{KeyVisitorPeriod, "fortnight", false},
		{KeyReferralInvitesPerDay, "0", true},
		{KeyReferralInvitesPerDay, "-3", false},
		{KeyReferralInvitesPerDay, "", false},
		{KeyReferralInvitesPerDay, "ten", false},
		{KeyReferralMinPayment, "USD:900, ils:3500", true},
		{KeyReferralMinPayment, "USD", false},
		{KeyReferralMinPayment, "USD:-1", false},
		{KeyReferralMinPayment, "DOLLAR:900", false},
		{KeyReferralExtraDisposable, "", true},
		{KeyReferralExtraDisposable, "Mailinator.com, tmp-mail.example.org", true},
		{KeyReferralExtraDisposable, "localhost", false}, // needs a dot
		{KeyReferralExtraDisposable, "bad_domain.com", false},
		{KeyReferralExtraDisposable, "-x.com", false},
		{KeySupportEmail, "Help Desk <help@example.org>", true},
		{KeySupportEmail, "", false},
		{KeyShortURLBase, "anything goes", true}, // KindString is free text
	}
	for _, c := range cases {
		err := validate(def(c.key), c.value)
		if c.ok {
			assert.NoError(t, err, "%s=%q", c.key, c.value)
		} else {
			assert.ErrorIs(t, err, service.ErrValidation, "%s=%q", c.key, c.value)
		}
	}
}

func TestParsers(t *testing.T) {
	m, err := ParseMoneyList(" usd:900 , ,ILS:3500,USD:1000")
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"USD": 1000, "ILS": 3500}, m, "last entry for a currency wins; blanks skipped")
	m, err = ParseMoneyList("")
	require.NoError(t, err)
	assert.Empty(t, m)
	_, err = ParseMoneyList("USD:9.00")
	assert.ErrorIs(t, err, service.ErrValidation)

	assert.Equal(t, []string{"a.com", "b.org"}, Domains(" A.com, ,b.ORG "))
	assert.Equal(t, []string{}, Domains(""))
	assert.Equal(t, []string{"USD", "ILS"}, Currencies("usd, ILS, usd, x, EURO"))
}

func TestMask(t *testing.T) {
	assert.Equal(t, "", mask(""))
	assert.Equal(t, "••••", mask("abcd"), "short secrets reveal nothing")
	assert.Equal(t, "••6789", mask("sk_live_123456789"))
}

func TestValueResolutionOrder(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "platform_setting"}, func() {
		ctx := context.Background()

		// Unknown key → empty, not a default from another key.
		assert.Equal(t, "", Value(ctx, "no.such.key"))

		// Env beats the catalog default.
		t.Setenv("INVITE_TTL_ORG", "48h")
		assert.Equal(t, 48*time.Hour, Duration(ctx, KeyInviteTTLOrg))
		items, err := List(ctx)
		require.NoError(t, err)
		assert.Equal(t, "env", itemFor(t, items, KeyInviteTTLOrg).Source)
		assert.Equal(t, "48h", itemFor(t, items, KeyInviteTTLOrg).Value)

		// A malformed env value falls back to the catalog default instead of zero.
		t.Setenv("INVITE_TTL_ORG", "a week")
		assert.Equal(t, 168*time.Hour, Duration(ctx, KeyInviteTTLOrg))

		// A DB override beats env.
		t.Setenv("INVITE_TTL_ORG", "48h")
		require.NoError(t, Set(ctx, KeyInviteTTLOrg, "24h", uuid.Nil))
		assert.Equal(t, 24*time.Hour, Duration(ctx, KeyInviteTTLOrg))
		items, err = List(ctx)
		require.NoError(t, err)
		it := itemFor(t, items, KeyInviteTTLOrg)
		assert.Equal(t, "db", it.Source)
		assert.NotNil(t, it.UpdatedAt)

		// Overwriting is an upsert, not a duplicate-key error.
		require.NoError(t, Set(ctx, KeyInviteTTLOrg, "12h", uuid.Nil))
		assert.Equal(t, 12*time.Hour, Duration(ctx, KeyInviteTTLOrg))

		// Bool and Int read the effective value.
		require.NoError(t, Set(ctx, KeyURLScreening, "off", uuid.Nil))
		assert.False(t, Bool(ctx, KeyURLScreening))
		n, ok := Int(ctx, KeyReferralInvitesPerDay)
		assert.True(t, ok)
		assert.Equal(t, 20, n)
		_, ok = Int(ctx, KeyMaxCombinedDiscount) // optional, empty by default
		assert.False(t, ok)

		// A failed validation leaves the stored value untouched.
		assert.ErrorIs(t, Set(ctx, KeyInviteTTLOrg, "never", uuid.Nil), service.ErrValidation)
		assert.Equal(t, 12*time.Hour, Duration(ctx, KeyInviteTTLOrg))
	})
}

func itemFor(t *testing.T, items []Item, key string) Item {
	t.Helper()
	for _, it := range items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no item %q", key)
	return Item{}
}
