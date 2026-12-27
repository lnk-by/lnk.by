package linkpassword

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseRemember(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0": 0, "90m": 90 * time.Minute, "12h": 12 * time.Hour, "7d": 7 * 24 * time.Hour, " 365d ": MaxRemember,
	} {
		got, err := ParseRemember(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "soon", "1w", "-1h", "366d", "x d", "1.5d"} {
		_, err := ParseRemember(in)
		assert.Error(t, err, "%q", in)
	}
}

// LINK_PASSWORD_REMEMBER: empty or invalid falls back to the built-in 12 hours.
func TestRememberFromEnv(t *testing.T) {
	assert.Equal(t, UnlockTTL, rememberFromEnv(""))
	assert.Equal(t, 30*24*time.Hour, rememberFromEnv("30d"))
	assert.Equal(t, time.Duration(0), rememberFromEnv("0"))
	assert.Equal(t, UnlockTTL, rememberFromEnv("forever"))
	assert.Equal(t, UnlockTTL, rememberFromEnv("400d"))
}

// A link's own remember duration: how long the cookie lasts, "ask every time", and a shortened choice
// applying at once to browsers unlocked before.
func TestGateRemember(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-session-secret")
	hash, err := Hash("letmein")
	require.NoError(t, err)
	now := time.Now()
	dur := func(d time.Duration) *time.Duration { return &d }
	unlock := func(key string, lock Lock) Result {
		r := Gate(Visit{Key: key, ClientIP: "198.51.100.7", Method: http.MethodPost, Password: "letmein", Secure: true}, lock, now)
		require.True(t, r.Unlocked)
		return r
	}
	revisit := func(key, cookie string, lock Lock, at time.Time) bool {
		return Gate(Visit{Key: key, Method: http.MethodGet, Cookie: cookie}, lock, at).Unlocked
	}

	t.Run("a link's duration sets the cookie's life", func(t *testing.T) {
		lock := Lock{Hash: hash, Version: 1, Remember: dur(time.Hour)}
		r := unlock("rem1", lock)
		require.NotNil(t, r.SetCookie)
		assert.Equal(t, 3600, r.SetCookie.MaxAge)
		assert.True(t, revisit("rem1", r.SetCookie.Value, lock, now.Add(59*time.Minute)))
		assert.False(t, revisit("rem1", r.SetCookie.Value, lock, now.Add(61*time.Minute)))
	})

	t.Run("no duration: the platform default (12 hours here)", func(t *testing.T) {
		r := unlock("rem2", Lock{Hash: hash, Version: 1})
		require.NotNil(t, r.SetCookie)
		assert.Equal(t, int(UnlockTTL.Seconds()), r.SetCookie.MaxAge)
	})

	t.Run("0 asks every time: no cookie, but a short-lived token for an interstitial", func(t *testing.T) {
		lock := Lock{Hash: hash, Version: 1, Remember: dur(0)}
		r := unlock("rem3", lock)
		assert.Nil(t, r.SetCookie)
		require.NotEmpty(t, r.Token)
		assert.True(t, Verify(r.Token, "rem3", 1, now.Add(10*time.Minute)), "the token still serves an interstitial's CTA")
		assert.False(t, Verify(r.Token, "rem3", 1, now.Add(16*time.Minute)))
		assert.False(t, revisit("rem3", r.Token, lock, now), "the token never counts as an unlock cookie")
	})

	t.Run("shortening applies at once to a cookie from before", func(t *testing.T) {
		long := Lock{Hash: hash, Version: 1, Remember: dur(7 * 24 * time.Hour)}
		r := unlock("rem4", long)
		require.NotNil(t, r.SetCookie)
		at := now.Add(time.Hour)
		assert.True(t, revisit("rem4", r.SetCookie.Value, long, at))
		assert.False(t, revisit("rem4", r.SetCookie.Value, Lock{Hash: hash, Version: 1, Remember: dur(12 * time.Hour)}, at), "now 12 h: a 7-day cookie outlives it")
		assert.False(t, revisit("rem4", r.SetCookie.Value, Lock{Hash: hash, Version: 1, Remember: dur(0)}, at), "now ask every time")
		// lengthening keeps the old cookie working until it ends
		assert.True(t, revisit("rem4", r.SetCookie.Value, Lock{Hash: hash, Version: 1, Remember: dur(30 * 24 * time.Hour)}, at))
	})
}
