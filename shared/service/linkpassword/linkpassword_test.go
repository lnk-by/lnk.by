package linkpassword

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/landingpage"
)

func TestValidate(t *testing.T) {
	assert.ErrorIs(t, Validate(""), ErrInvalid)
	assert.ErrorIs(t, Validate("abc"), ErrInvalid)
	assert.NoError(t, Validate("abcd"))
	assert.NoError(t, Validate("пароль")) // counted in characters, not bytes
	assert.NoError(t, Validate(strings.Repeat("x", MaxLength)))
	assert.ErrorIs(t, Validate(strings.Repeat("x", MaxLength+1)), ErrInvalid, "bcrypt's 72-byte limit")
}

func TestHashAndCheck(t *testing.T) {
	hash, err := Hash("open sesame")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(hash, "$2"), "a bcrypt hash")
	assert.NotContains(t, hash, "open sesame")

	assert.True(t, Check(hash, "open sesame"))
	assert.False(t, Check(hash, "open sesame "))
	assert.False(t, Check(hash, ""))
	assert.False(t, Check("", "open sesame"))

	_, err = Hash("abc")
	assert.ErrorIs(t, err, ErrInvalid)

	// the same password hashes differently each time (salt), so re-setting it changes the hash
	again, err := Hash("open sesame")
	require.NoError(t, err)
	assert.NotEqual(t, hash, again)
}

func TestTokenSignVerify(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-session-secret")
	now := time.Unix(1_800_000_000, 0)
	exp := now.Add(UnlockTTL)
	tok := Sign("abc", 3, exp)

	assert.True(t, Verify(tok, "abc", 3, now))
	assert.True(t, Verify(tok, "abc", 3, exp.Add(-time.Second)))
	assert.False(t, Verify(tok, "abc", 3, exp), "expired at exp")
	assert.False(t, Verify(tok, "abc", 3, now.Add(13*time.Hour)), "expired after 12h")
	assert.False(t, Verify(tok, "abd", 3, now), "bound to the link")
	assert.False(t, Verify(tok, "abc", 4, now), "a new password version invalidates it")
	assert.False(t, Verify("", "abc", 3, now))
	assert.False(t, Verify("garbage", "abc", 3, now))

	// tampering with the expiry (or anything else) breaks the signature
	parts := strings.Split(tok, ".")
	parts[2] = "9999999999"
	assert.False(t, Verify(strings.Join(parts, "."), "abc", 3, now))

	// another secret (another deployment) doesn't accept it
	t.Setenv("SESSION_SECRET", "another-secret")
	assert.False(t, Verify(tok, "abc", 3, now))
}

func TestCookie(t *testing.T) {
	exp := time.Now().Add(UnlockTTL)
	c := Cookie("abc", "tok", exp, UnlockTTL, true)
	assert.Equal(t, CookieName("abc"), c.Name)
	assert.True(t, strings.HasPrefix(c.Name, cookiePrefix))
	assert.NotEqual(t, CookieName("abc"), CookieName("abd"))
	assert.Equal(t, "/", c.Path)
	assert.True(t, c.HttpOnly)
	assert.True(t, c.Secure)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
	assert.Equal(t, int(UnlockTTL.Seconds()), c.MaxAge)
	assert.False(t, Cookie("abc", "tok", exp, UnlockTTL, false).Secure, "not Secure over plain HTTP")

	// a weird custom key still yields a valid cookie name
	assert.NoError(t, (&http.Cookie{Name: CookieName("a b;c=d"), Value: "x"}).Valid())
}

func TestPickLanguage(t *testing.T) {
	assert.Equal(t, "en", PickLanguage(""))
	assert.Equal(t, "en", PickLanguage("fr-FR,fr;q=0.9"))
	assert.Equal(t, "ru", PickLanguage("ru-RU,ru;q=0.9,en;q=0.8"))
	assert.Equal(t, "he", PickLanguage("he"))
	assert.Equal(t, "he", PickLanguage("iw-IL"))
	assert.Equal(t, "en", PickLanguage("ru;q=0.5,en;q=0.9"))
	assert.Equal(t, "ru", PickLanguage("fr,ru;q=0.7"))
	assert.Equal(t, "en", PickLanguage("ru;q=0"))
}

func TestFormPage(t *testing.T) {
	en := FormPage("en", msgNone)
	assert.Contains(t, en, `<html lang="en" dir="ltr">`)
	assert.Contains(t, en, `method="post"`)
	assert.Contains(t, en, `name="password"`)
	assert.Contains(t, en, "Password required")
	assert.NotContains(t, en, `role="alert"`)

	he := FormPage("he", msgWrong)
	assert.Contains(t, he, `dir="rtl"`)
	assert.Contains(t, he, catalog["he"][msgWrong])

	assert.Contains(t, FormPage("ru", msgTooMany), catalog["ru"][msgTooMany])
	assert.Contains(t, FormPage("xx", msgNone), `lang="en"`)

	// every language has every message
	for lang, m := range catalog {
		for k := msgTitle; k <= msgTooMany; k++ {
			assert.NotEmptyf(t, m[k], "%s message %d", lang, k)
		}
	}
}

func TestGate(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-session-secret")
	hash, err := Hash("letmein")
	require.NoError(t, err)
	lock := Lock{Hash: hash, Version: 1}
	now := time.Now()
	base := Visit{Key: "gate1", ClientIP: "198.51.100.1", Secure: true, ShortURL: "https://s.test/gate1"}

	t.Run("crawler gets a neutral card", func(t *testing.T) {
		v := base
		v.Crawler = true
		r := Gate(v, lock, now)
		require.False(t, r.Unlocked)
		assert.Equal(t, http.StatusOK, r.Status)
		assert.Contains(t, r.Body, `property="og:title" content="Protected link"`)
		assert.Contains(t, r.Body, `content="https://s.test/gate1"`)
		assert.NotContains(t, r.Body, "og:image")
		assert.NotContains(t, r.Body, "http-equiv=\"refresh\"")
	})

	t.Run("GET shows the form", func(t *testing.T) {
		v := base
		v.Method = http.MethodGet
		v.AcceptLanguage = "ru"
		r := Gate(v, lock, now)
		require.False(t, r.Unlocked)
		assert.Equal(t, http.StatusOK, r.Status)
		assert.Contains(t, r.Body, catalog["ru"][msgTitle])
		assert.Equal(t, "no-store", r.Headers["Cache-Control"])
		assert.Equal(t, "text/html; charset=utf-8", r.Headers["Content-Type"])
	})

	t.Run("wrong password shows the form with an error", func(t *testing.T) {
		v := base
		v.Method, v.Password = http.MethodPost, "nope"
		r := Gate(v, lock, now)
		require.False(t, r.Unlocked)
		assert.Equal(t, http.StatusForbidden, r.Status)
		assert.Contains(t, r.Body, catalog["en"][msgWrong])
		assert.Nil(t, r.SetCookie)
	})

	t.Run("right password unlocks and sets the cookie", func(t *testing.T) {
		v := base
		v.Method, v.Password = http.MethodPost, "letmein"
		r := Gate(v, lock, now)
		require.True(t, r.Unlocked)
		require.NotNil(t, r.SetCookie)
		assert.Equal(t, CookieName("gate1"), r.SetCookie.Name)
		assert.Equal(t, r.Token, r.SetCookie.Value)
		assert.True(t, r.SetCookie.Secure)

		// the cookie unlocks the next visit without a password
		v2 := base
		v2.Method, v2.Cookie = http.MethodGet, r.SetCookie.Value
		r2 := Gate(v2, lock, now.Add(time.Hour))
		assert.True(t, r2.Unlocked)
		assert.Nil(t, r2.SetCookie)
		assert.Equal(t, r.Token, r2.Token)

		// ...but not after 12 hours
		assert.False(t, Gate(v2, lock, now.Add(UnlockTTL+time.Minute)).Unlocked)
		// ...nor after the password changed (version bump)
		assert.False(t, Gate(v2, Lock{Hash: hash, Version: 2}, now.Add(time.Hour)).Unlocked)
		// ...nor for another link
		v3 := v2
		v3.Key = "gate2"
		assert.False(t, Gate(v3, lock, now.Add(time.Hour)).Unlocked)
	})

	t.Run("attempts are limited per client IP and link", func(t *testing.T) {
		v := base
		v.Key, v.ClientIP, v.Method, v.Password = "gate-rl", "203.0.113.9", http.MethodPost, "wrong"
		for i := 0; i < attemptLimit; i++ {
			assert.Equal(t, http.StatusForbidden, Gate(v, lock, now).Status, "attempt %d", i+1)
		}
		r := Gate(v, lock, now)
		assert.Equal(t, http.StatusTooManyRequests, r.Status)
		assert.NotEmpty(t, r.Headers["Retry-After"])
		assert.Contains(t, r.Body, catalog["en"][msgTooMany])

		// even the right password is refused while throttled
		v.Password = "letmein"
		assert.False(t, Gate(v, lock, now).Unlocked)

		// another IP, or another link, is not affected
		other := v
		other.ClientIP = "203.0.113.10"
		assert.True(t, Gate(other, lock, now).Unlocked)
		other = v
		other.Key = "gate-rl-2"
		assert.True(t, Gate(other, lock, now).Unlocked)

		// a GET (showing the form) is never throttled
		v.Method = http.MethodGet
		assert.Equal(t, http.StatusOK, Gate(v, lock, now).Status)
	})
}

func customPage(cfg map[string]any) *landingpage.LandingPage {
	info, _ := landingpage.TemplateByName(landingpage.PasswordTemplate)
	c := landingpage.Config{}
	for k, v := range info.Defaults {
		c[k] = v
	}
	for k, v := range cfg {
		c[k] = v
	}
	return &landingpage.LandingPage{ID: uuid.Must(uuid.NewV4()), Template: landingpage.PasswordTemplate, Configuration: c}
}

func TestGateCustomPage(t *testing.T) {
	t.Setenv("SESSION_SECRET", "test-session-secret")
	hash, err := Hash("letmein")
	require.NoError(t, err)
	pg := customPage(map[string]any{
		"headline": "ACME members area", "headline@ru": "Зона участников ACME", "languages": []any{"en", "ru"},
		"logo": "/landingpages/images/org/acme.png",
	})
	lock := Lock{Hash: hash, Version: 1, Page: pg}
	now := time.Now()
	base := Visit{Key: "gate-custom", ClientIP: "198.51.100.77", Secure: true, ShortURL: "https://s.test/gate-custom"}

	t.Run("GET renders the custom page", func(t *testing.T) {
		v := base
		v.Method = http.MethodGet
		r := Gate(v, lock, now)
		require.False(t, r.Unlocked)
		assert.Equal(t, http.StatusOK, r.Status)
		assert.Contains(t, r.Body, "ACME members area")
		assert.Contains(t, r.Body, `name="password"`)
		assert.NotContains(t, r.Body, "action=", "the form posts back to the link's own address")
		assert.NotContains(t, r.Body, catalog["en"][msgTitle], "not the built-in form")
		assert.Equal(t, "no-store", r.Headers["Cache-Control"])
		assert.Equal(t, "DENY", r.Headers["X-Frame-Options"])
	})

	t.Run("the page language follows Accept-Language", func(t *testing.T) {
		v := base
		v.Method, v.AcceptLanguage = http.MethodGet, "ru-RU,ru;q=0.9,en;q=0.5"
		assert.Contains(t, Gate(v, lock, now).Body, "Зона участников ACME")
		v.AcceptLanguage = "de"
		assert.Contains(t, Gate(v, lock, now).Body, "ACME members area")
	})

	t.Run("a wrong password shows the error inside the custom page", func(t *testing.T) {
		v := base
		v.Method, v.Password = http.MethodPost, "nope"
		r := Gate(v, lock, now)
		assert.Equal(t, http.StatusForbidden, r.Status)
		assert.Contains(t, r.Body, "ACME members area")
		assert.Contains(t, r.Body, `class="pw-error"`)
		assert.Contains(t, r.Body, "Wrong password. Please try again.")
	})

	t.Run("throttled shows the retry time inside the custom page", func(t *testing.T) {
		v := base
		v.Key, v.ClientIP, v.Method, v.Password = "gate-custom-rl", "203.0.113.77", http.MethodPost, "wrong"
		for i := 0; i < attemptLimit; i++ {
			Gate(v, lock, now)
		}
		r := Gate(v, lock, now)
		assert.Equal(t, http.StatusTooManyRequests, r.Status)
		assert.NotEmpty(t, r.Headers["Retry-After"])
		assert.Contains(t, r.Body, "ACME members area")
		assert.Regexp(t, `Too many attempts\. Try again in \d+ min\.`, r.Body)
	})

	t.Run("the right password unlocks", func(t *testing.T) {
		v := base
		v.Method, v.Password = http.MethodPost, "letmein"
		r := Gate(v, lock, now)
		assert.True(t, r.Unlocked)
		assert.NotNil(t, r.SetCookie)
	})

	t.Run("a crawler gets the page's heading and logo, never the form", func(t *testing.T) {
		v := base
		v.Crawler = true
		r := Gate(v, lock, now)
		assert.Equal(t, http.StatusOK, r.Status)
		assert.Contains(t, r.Body, `property="og:title" content="ACME members area"`)
		assert.Contains(t, r.Body, `property="og:image" content="https://s.test/landingpages/images/org/acme.png"`)
		assert.Contains(t, r.Body, `content="This link is password-protected."`)
		assert.NotContains(t, r.Body, `name="password"`)
	})

	t.Run("a page that can't render falls back to the built-in form", func(t *testing.T) {
		broken := Lock{Hash: hash, Version: 1, Page: &landingpage.LandingPage{Template: "no-such-layout"}}
		v := base
		v.Method = http.MethodGet
		r := Gate(v, broken, now)
		assert.Equal(t, http.StatusOK, r.Status)
		assert.Contains(t, r.Body, catalog["en"][msgTitle])
	})
}

func TestAbsoluteURL(t *testing.T) {
	assert.Equal(t, "https://s.test/img/a.png", absoluteURL("/img/a.png", "https://s.test/go/x"))
	assert.Equal(t, "https://cdn.test/a.png", absoluteURL("https://cdn.test/a.png", "https://s.test/x"))
	assert.Equal(t, "", absoluteURL("javascript:alert(1)", "https://s.test/x"))
	assert.Equal(t, "", absoluteURL("/a.png", ""))
	assert.Equal(t, "", absoluteURL("", "https://s.test/x"))
}
