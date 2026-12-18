package auth

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// bcryptCost balances security and login latency; 12 is a common production choice.
const bcryptCost = 12

// Password policy: hardcoded defaults, overridable per-instance by env. MinLen is clamped to a hard
// floor so an operator can tighten the policy but never weaken it below a safe minimum.
const (
	pwFloorMinLen   = 8   // absolute minimum; PASSWORD_MIN_LENGTH can't go below this
	pwDefaultMinLen = 10  // default when PASSWORD_MIN_LENGTH is unset
	pwDefaultMaxLen = 200 // guards against DoS-via-huge-bcrypt-input
)

// PasswordPolicy is the resolved signup/reset password rules for this instance.
type PasswordPolicy struct {
	MinLen       int
	MaxLen       int
	RequireMixed bool // require letters mixed with a digit or symbol
}

// Policy resolves the active password policy from env over the hardcoded defaults:
//
//	PASSWORD_MIN_LENGTH, PASSWORD_MAX_LENGTH, PASSWORD_REQUIRE_MIXED (true|false).
//
// The common-password deny-list is always on.
func Policy() PasswordPolicy {
	p := PasswordPolicy{MinLen: pwDefaultMinLen, MaxLen: pwDefaultMaxLen, RequireMixed: true}
	if v, ok := envInt("PASSWORD_MIN_LENGTH"); ok && v > 0 {
		p.MinLen = v
	}
	if p.MinLen < pwFloorMinLen {
		p.MinLen = pwFloorMinLen
	}
	if v, ok := envInt("PASSWORD_MAX_LENGTH"); ok && v > 0 {
		p.MaxLen = v
	}
	if v, ok := envBool("PASSWORD_REQUIRE_MIXED"); ok {
		p.RequireMixed = v
	}
	return p
}

// PasswordMinLength is the active minimum length (for surfacing in the signup UI hint).
func PasswordMinLength() int { return Policy().MinLen }

// ErrWeakPassword is returned by ValidatePassword when a password fails policy.
var ErrWeakPassword = errors.New("weak password")

// commonPasswords is a tiny deny-list of the most-abused passwords. Not a substitute for a breach
// database, just a cheap floor against the worst choices.
var commonPasswords = map[string]struct{}{
	"password": {}, "password1": {}, "password123": {}, "12345678": {}, "123456789": {},
	"1234567890": {}, "qwertyuiop": {}, "letmein123": {}, "iloveyou1": {}, "admin12345": {},
	"welcome123": {}, "changeme123": {}, "passw0rd": {},
}

// HashPassword returns a bcrypt hash of pw.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// CheckPassword reports whether pw matches the bcrypt hash. Constant-time via bcrypt. A dummy/empty
// hash always returns false but still spends time, so callers can compare against a placeholder for
// unknown accounts to avoid leaking existence by timing.
func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// ValidatePassword enforces the signup/reset password policy: a minimum length, some variety, and not
// a well-known weak password. Returns ErrWeakPassword (wrapped) on failure.
func ValidatePassword(pw string) error {
	pol := Policy()
	if len(pw) < pol.MinLen {
		return fmt.Errorf("%w: must be at least %d characters", ErrWeakPassword, pol.MinLen)
	}
	if len(pw) > pol.MaxLen {
		return fmt.Errorf("%w: is too long", ErrWeakPassword)
	}
	if _, bad := commonPasswords[strings.ToLower(pw)]; bad {
		return fmt.Errorf("%w: is too common", ErrWeakPassword)
	}
	if pol.RequireMixed {
		var hasLetter, hasOther bool
		for _, r := range pw {
			if unicode.IsLetter(r) {
				hasLetter = true
			} else {
				hasOther = true
			}
		}
		if !hasLetter || !hasOther {
			return fmt.Errorf("%w: must mix letters with digits or symbols", ErrWeakPassword)
		}
	}
	return nil
}

func envInt(key string) (int, bool) {
	if s := os.Getenv(key); s != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func envBool(key string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "1", "on", "yes":
		return true, true
	case "false", "0", "off", "no":
		return false, true
	}
	return false, false
}
