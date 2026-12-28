package routing

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Random split (A/B): a condition may test rnd, a number in [0, 1) drawn once per visit and per router.
// It is derived from a random visitor id kept in a first-party cookie, hashed with the router id, so:
//   - every branch of one router sees the same rnd (first-match order can't skew the percentages:
//     "A: rnd < 0.3, B: rnd < 0.6" gives A 30%, B 30%, the rest 40%);
//   - the same visitor gets the same branch on every visit (sticky) while the cookie lives;
//   - two routers split independently (a visitor in A of one router is not always in A of another).
//
// Without the cookie (first visit, cookies blocked) a fresh id is drawn for the request, so the value is
// still uniformly random — just not sticky. See docs/FLOWS.md.

// VisitorCookie is the name of the first-party cookie holding the visitor id.
const VisitorCookie = "lnk_v"

// visitorCookieMaxAge keeps a visitor's split assignment for a year.
const visitorCookieMaxAge = 365 * 24 * time.Hour

// NewVisitorID returns a fresh random visitor id (32 hex chars). A variable so tests can make it
// deterministic.
var NewVisitorID = func() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

var visitorIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidVisitorID reports whether a cookie value looks like an id we issued (anything else is ignored).
func ValidVisitorID(id string) bool { return visitorIDPattern.MatchString(id) }

// RndFor derives a router's rnd for a visitor: a uniform number in [0, 1) from SHA-256(visitor|router).
func RndFor(visitor, routerID string) float64 {
	sum := sha256.Sum256([]byte(visitor + "|" + routerID))
	// the top 53 bits fill a float64 mantissa exactly: uniform over [0, 1)
	return float64(binary.BigEndian.Uint64(sum[:8])>>11) / (1 << 53)
}

// stringLiteral matches a CEL string literal (single, double or triple quoted), so a word inside a
// string ("rnd") is not taken for the variable.
var stringLiteral = regexp.MustCompile(`(?s)"""(?:[^\\]|\\.)*?"""|'''(?:[^\\]|\\.)*?'''|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)

var rndIdent = regexp.MustCompile(`(^|[^A-Za-z0-9_.])rnd([^A-Za-z0-9_]|$)`)

// UsesRnd reports whether a condition references the rnd variable — only then does a router need the
// visitor cookie (so links without a split never set one).
func UsesRnd(expr string) bool {
	if !strings.Contains(expr, "rnd") {
		return false
	}
	return rndIdent.MatchString(stringLiteral.ReplaceAllString(expr, `""`))
}

// VisitorCookieFor builds the Set-Cookie for a visitor id: long-lived, first-party, HttpOnly (no page
// script needs it), SameSite=Lax (sent on top-level navigation, which is how a short link is opened),
// Secure when served over HTTPS.
func VisitorCookieFor(id string, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     VisitorCookie,
		Value:    id,
		Path:     "/",
		MaxAge:   int(visitorCookieMaxAge / time.Second),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// VisitorFromCookieHeader finds a valid visitor id in a raw Cookie header (or in Lambda's split cookie
// list joined with "; "). Returns "" when there is none.
func VisitorFromCookieHeader(header string) string {
	for _, part := range strings.Split(header, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && name == VisitorCookie && ValidVisitorID(value) {
			return value
		}
	}
	return ""
}
