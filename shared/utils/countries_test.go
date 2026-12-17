package utils

import "testing"

func TestValidCountryCode(t *testing.T) {
	valid := []string{"US", "GB", "IL", "DE", "ZW"}
	for _, c := range valid {
		if !ValidCountryCode(c) {
			t.Errorf("expected %q to be a valid country code", c)
		}
	}
	// Well-formed but not real ISO-3166 alpha-2 countries, plus wrong case / wrong shape.
	invalid := []string{"", "UK", "ZZ", "XX", "us", "USA", "U"}
	for _, c := range invalid {
		if ValidCountryCode(c) {
			t.Errorf("expected %q to be rejected", c)
		}
	}
	if n := len(validCountries); n != 249 {
		t.Errorf("expected 249 country codes, got %d", n)
	}
}
