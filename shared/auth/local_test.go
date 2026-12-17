package auth

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashAndCheckPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	require.NoError(t, err)
	assert.True(t, CheckPassword(h, "correct horse battery"))
	assert.False(t, CheckPassword(h, "wrong"))
	assert.False(t, CheckPassword("", "anything")) // dummy hash never matches
}

func TestValidatePassword(t *testing.T) {
	assert.NoError(t, ValidatePassword("sunflower7!"))
	for _, bad := range []string{"short1!", "password123", "allletters", "1234567890"} {
		assert.ErrorIs(t, ValidatePassword(bad), ErrWeakPassword, "input %q", bad)
	}
}

func TestPasswordPolicyFromEnv(t *testing.T) {
	// Env can tighten the policy.
	t.Setenv("PASSWORD_MIN_LENGTH", "16")
	assert.Equal(t, 16, PasswordMinLength())
	assert.ErrorIs(t, ValidatePassword("sunflower7!"), ErrWeakPassword) // 11 chars < 16
	assert.NoError(t, ValidatePassword("sunflower-garden-7"))

	// It can relax 'mixed', but not drop below the hard length floor.
	t.Setenv("PASSWORD_MIN_LENGTH", "4")
	t.Setenv("PASSWORD_REQUIRE_MIXED", "false")
	assert.Equal(t, pwFloorMinLen, PasswordMinLength()) // clamped up to the floor
	assert.NoError(t, ValidatePassword("allletters"))   // mixed no longer required
	assert.ErrorIs(t, ValidatePassword("short"), ErrWeakPassword)
}

func TestLocalAuthenticatorRoundTrip(t *testing.T) {
	const secret = "test-session-secret"
	id := uuid.Must(uuid.NewV4())
	tok, err := GenerateSessionToken(secret, id, "u@example.com", []string{"service"}, time.Hour)
	require.NoError(t, err)

	a := NewLocalAuthenticator(secret)
	req, _ := http.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	p, err := a.Authenticate(req)
	require.NoError(t, err)
	assert.Equal(t, id, p.ID)
	assert.Equal(t, "u@example.com", p.Email)
	assert.True(t, p.HasRole("service"))

	// Wrong secret → invalid.
	req2, _ := http.NewRequest("GET", "/", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	_, err = NewLocalAuthenticator("other-secret").Authenticate(req2)
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// No header → no credentials (treated as anonymous upstream).
	req3, _ := http.NewRequest("GET", "/", nil)
	_, err = a.Authenticate(req3)
	assert.ErrorIs(t, err, ErrNoCredentials)
}

func TestExpiredSessionToken(t *testing.T) {
	const secret = "s"
	tok, err := GenerateSessionToken(secret, uuid.Must(uuid.NewV4()), "e", nil, -time.Minute)
	require.NoError(t, err)
	req, _ := http.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	_, err = NewLocalAuthenticator(secret).Authenticate(req)
	assert.ErrorIs(t, err, ErrInvalidCredentials)
}

// A reset token is signed with secret+pw_changed_at; once the password changes (anchor changes), the
// old token no longer verifies — single-use without a table.
func TestPurposeTokenSingleUseViaAnchor(t *testing.T) {
	const secret = "s"
	id := uuid.Must(uuid.NewV4())
	anchor1 := "2026-01-01T00:00:00Z"

	tok, err := GeneratePurposeToken(secret, anchor1, id, PurposeReset, time.Hour)
	require.NoError(t, err)

	got, err := ParsePurposeToken(tok, secret, anchor1, PurposeReset)
	require.NoError(t, err)
	assert.Equal(t, id, got)

	// Password changed → new anchor → old reset token invalid.
	_, err = ParsePurposeToken(tok, secret, "2026-02-02T00:00:00Z", PurposeReset)
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	// Wrong purpose rejected.
	_, err = ParsePurposeToken(tok, secret, anchor1, PurposeVerify)
	assert.True(t, errors.Is(err, ErrInvalidCredentials))
}
