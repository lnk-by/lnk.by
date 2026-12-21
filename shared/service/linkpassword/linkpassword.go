// Package linkpassword protects a short link with a password: hashing and checking the password,
// the signed "unlocked" token remembered in a cookie, the per-client attempt limiter, and the small
// server-rendered pages (the password form and the neutral page social crawlers get). It is
// transport-agnostic: Gate decides what a visit gets, and the standalone server (shared/httpapi) and
// the AWS redirect lambda only translate their request/response types around it, so both behave the
// same. See docs/LINK_PASSWORD.md.
package linkpassword

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/ratelimit"
	"github.com/lnk.by/shared/service/landingpage"
)

const (
	// MinLength / MaxLength bound a link password. A link password is a shared access code, not an
	// account credential, so the floor is lower than the account policy; the ceiling is bcrypt's
	// 72-byte input limit (longer input is rejected rather than silently truncated).
	MinLength = 4
	MaxLength = 72

	// UnlockTTL is how long a successful unlock is remembered for that link in that browser.
	UnlockTTL = 12 * time.Hour

	// FormField is the password field of the form POST.
	FormField = "password"

	// cookiePrefix + a hash of the key names the per-link unlock cookie. The cookie is scoped to the
	// whole host (Path=/) because the public path of a link differs between deployments (/go/<key> on
	// the server, /<key> on a short domain rewritten by a proxy), so a path-scoped cookie could miss.
	cookiePrefix = "lnk_unlock_"

	tokenVersion = "v1"
)

// ErrInvalid is returned (wrapped) by Validate for a password outside the length bounds.
var ErrInvalid = errors.New("invalid link password")

// Validate checks a new link password against the length bounds.
func Validate(pw string) error {
	if utf8.RuneCountInString(pw) < MinLength {
		return fmt.Errorf("%w: must be at least %d characters", ErrInvalid, MinLength)
	}
	if len(pw) > MaxLength {
		return fmt.Errorf("%w: must be at most %d bytes", ErrInvalid, MaxLength)
	}
	return nil
}

// Hash validates and hashes a link password with the same bcrypt helper local-auth account passwords
// use. Only the hash is ever stored.
func Hash(pw string) (string, error) {
	if err := Validate(pw); err != nil {
		return "", err
	}
	return auth.HashPassword(pw)
}

// Check reports whether pw matches the stored hash (constant-time via bcrypt).
func Check(hash, pw string) bool {
	if hash == "" || pw == "" || len(pw) > MaxLength {
		return false
	}
	return auth.CheckPassword(hash, pw)
}

// ---- unlock token ----------------------------------------------------------------------------

var (
	fallbackOnce   sync.Once
	fallbackSecret []byte
)

// secret is the HMAC key for unlock tokens: the server's SESSION_SECRET (the same secret local-auth
// session tokens are signed with). When it is not configured (e.g. AUTH_MODE=jwt deployments, or the
// redirect lambda without it) a random per-process secret is used instead: tokens then stop working
// after a restart / on another instance, so visitors are simply asked for the password again.
func secret() []byte {
	if s := auth.SessionSecret(); s != "" {
		return []byte(s)
	}
	fallbackOnce.Do(func() {
		fallbackSecret = make([]byte, 32)
		if _, err := rand.Read(fallbackSecret); err != nil {
			panic("linkpassword: no randomness for the fallback secret: " + err.Error())
		}
		slog.Warn("SESSION_SECRET is not set: password-protected link unlocks are remembered only by this process")
	})
	return fallbackSecret
}

func mac(key string, version int, exp int64) string {
	h := hmac.New(sha256.New, secret())
	// NUL separators: a key can't contain one, so (key, version, exp) maps to a unique message.
	_, _ = fmt.Fprintf(h, "link-unlock\x00%s\x00%d\x00%d", key, version, exp)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// Sign returns an unlock token for the link key at password version, valid until exp. The token is
// bound to the key and the version: changing or removing the password bumps the version, which
// invalidates every outstanding token for that link.
func Sign(key string, version int, exp time.Time) string {
	e := exp.Unix()
	return tokenVersion + "." + strconv.Itoa(version) + "." + strconv.FormatInt(e, 10) + "." + mac(key, version, e)
}

// Verify reports whether token is a valid, unexpired unlock token for key at password version.
func Verify(token, key string, version int, now time.Time) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != tokenVersion {
		return false
	}
	v, err := strconv.Atoi(parts[1])
	if err != nil || v != version {
		return false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || now.Unix() >= exp {
		return false
	}
	return hmac.Equal([]byte(parts[3]), []byte(mac(key, version, exp)))
}

// CookieName is the name of the unlock cookie for a link key (a hash, so any key is a valid name).
func CookieName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return cookiePrefix + hex.EncodeToString(sum[:8])
}

// Cookie builds the unlock cookie (lifetime UnlockTTL, ending at exp): HttpOnly, SameSite=Lax, Secure
// when the request came over HTTPS.
func Cookie(key, token string, exp time.Time, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName(key),
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(UnlockTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ---- brute-force limiter ---------------------------------------------------------------------

// Attempts allowed per client IP and link in one window. Per-process (see package ratelimit): on the
// standalone server that is the whole service; each redirect-lambda instance counts on its own.
const (
	attemptLimit  = 10
	attemptWindow = 15 * time.Minute
)

var limiter = ratelimit.New(attemptLimit, attemptWindow)

// allowAttempt records a password attempt for (ip, key) and reports whether it is within the limit.
func allowAttempt(ip, key string) (bool, time.Duration) {
	return limiter.Allow(ip + "\x00" + key)
}

// ---- gate --------------------------------------------------------------------------------------

// Lock is a protected link's password state.
type Lock struct {
	Hash    string
	Version int
	// Page is the link's custom password page (a landing page of the Password-page template, active and
	// in the link's org), nil for the built-in form. See docs/LINK_PASSWORD.md, "Custom password page".
	Page *landingpage.LandingPage
}

// Visit is what Gate needs to know about a request to a protected link.
type Visit struct {
	Method         string // the HTTP method; POST submits the form
	Key            string
	ClientIP       string // as resolved by the transport (trusted-proxy aware)
	AcceptLanguage string
	Crawler        bool   // a social/messenger preview crawler
	Cookie         string // the value of the unlock cookie (CookieName(Key)), "" if absent
	Password       string // the submitted password (POST)
	Secure         bool   // the request came over HTTPS (sets the cookie's Secure flag)
	ShortURL       string // the public absolute URL of the link (og:url of the crawler page)
}

// Result is Gate's decision. Unlocked means "continue with the normal redirect (count the click)";
// otherwise the transport writes Status, Headers and Body as they are.
type Result struct {
	Unlocked bool
	// Token is a valid unlock token for the link when Unlocked (the cookie's, or a freshly minted one).
	// The redirect hands it to an interstitial landing page so its CTA can resolve the target.
	Token string
	// SetCookie is set after a successful form POST: the transport must send it with the redirect,
	// which should be a 303 See Other (the browser then GETs the destination).
	SetCookie *http.Cookie

	Status  int
	Headers map[string]string
	Body    string
}

// Gate decides what a visit to a password-protected link gets. The caller has already checked that
// the link resolves (exists, is inside its validity window) and is within its click limits, so an
// expired or exhausted link never shows a form.
//
//   - a preview crawler gets a neutral "protected link" page (no target title/image, no redirect);
//   - a valid unlock cookie → Unlocked;
//   - GET → the password form;
//   - POST → rate limit (per client IP + link), then check: correct → Unlocked + SetCookie, wrong → the
//     form again with an error (403), too many attempts → the form with an error (429 + Retry-After).
func Gate(v Visit, lock Lock, now time.Time) Result {
	if v.Crawler {
		return page(http.StatusOK, crawlerPageFor(lock.Page, v.ShortURL))
	}
	if v.Cookie != "" && Verify(v.Cookie, v.Key, lock.Version, now) {
		return Result{Unlocked: true, Token: v.Cookie}
	}
	form := formRenderer(lock.Page, v.AcceptLanguage)
	if v.Method != http.MethodPost {
		return page(http.StatusOK, form(msgNone, 0))
	}
	if ok, retry := allowAttempt(v.ClientIP, v.Key); !ok {
		r := page(http.StatusTooManyRequests, form(msgTooMany, retry))
		r.Headers["Retry-After"] = strconv.Itoa(int(retry.Seconds()) + 1)
		return r
	}
	if !Check(lock.Hash, v.Password) {
		return page(http.StatusForbidden, form(msgWrong, 0))
	}
	exp := now.Add(UnlockTTL)
	token := Sign(v.Key, lock.Version, exp)
	return Result{Unlocked: true, Token: token, SetCookie: Cookie(v.Key, token, exp, v.Secure)}
}

// formRenderer returns the password form for this visit: the link's custom password page when it has
// one (in the page language best matching the visitor's Accept-Language), else the built-in form. A
// custom page that fails to render falls back to the built-in form.
func formRenderer(custom *landingpage.LandingPage, acceptLanguage string) func(msg msgKey, retry time.Duration) string {
	builtin := func(msg msgKey, _ time.Duration) string { return FormPage(PickLanguage(acceptLanguage), msg) }
	if custom == nil {
		return builtin
	}
	lang := landingpage.PickPageLanguage(custom.Configuration, acceptLanguage)
	return func(msg msgKey, retry time.Duration) string {
		var st landingpage.GateState
		switch msg {
		case msgWrong:
			st.Error = landingpage.GateWrong
		case msgTooMany:
			st.Error, st.RetryMinutes = landingpage.GateThrottled, landingpage.RetryMinutes(retry)
		}
		html, err := landingpage.RenderPasswordGate(custom, lang, st)
		if err != nil {
			slog.Warn("custom password page failed to render; using the built-in form", "page", custom.ID, "error", err)
			return builtin(msg, retry)
		}
		return html
	}
}

func page(status int, body string) Result {
	return Result{
		Status: status,
		Body:   body,
		Headers: map[string]string{
			"Content-Type":    "text/html; charset=utf-8",
			"Cache-Control":   "no-store",
			"Referrer-Policy": "no-referrer",
			"X-Frame-Options": "DENY",
			"X-Robots-Tag":    "noindex, nofollow",
		},
	}
}
