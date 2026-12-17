package auth

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"
)

// bcryptCost balances security and login latency; 12 is a common production choice.
const bcryptCost = 12

// minPasswordLen is the shortest password accepted at signup/reset.
const minPasswordLen = 10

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
	if len(pw) < minPasswordLen {
		return fmt.Errorf("%w: must be at least %d characters", ErrWeakPassword, minPasswordLen)
	}
	if len(pw) > 200 {
		return fmt.Errorf("%w: is too long", ErrWeakPassword)
	}
	if _, bad := commonPasswords[strings.ToLower(pw)]; bad {
		return fmt.Errorf("%w: is too common", ErrWeakPassword)
	}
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
	return nil
}
