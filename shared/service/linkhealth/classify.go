package linkhealth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/lnk.by/shared/netguard"
)

// Cause is why a check failed (docs/LINK_HEALTH.md, "What a check is").
type Cause string

const (
	CauseNone         Cause = ""
	CauseUnreachable  Cause = "unreachable"  // DNS, refused, timeout, TLS, blocked address: the site can't be reached
	CauseFailing      Cause = "failing"      // 5xx (or a redirect loop): the site answers with errors
	CauseGone         Cause = "gone"         // 404, 410 and other 4xx: the page no longer exists
	CauseUnverifiable Cause = "unverifiable" // 401, 403, 429: bot protection or a login wall; can't tell
)

// Failover reports whether the cause is one the redirect fails over for (every failure but unverifiable).
func (c Cause) Failover() bool { return c != CauseNone && c != CauseUnverifiable }

// Kind is what a target checks.
type Kind string

const (
	KindHost Kind = "host" // the host's root: is the site up at all
	KindURL  Kind = "url"  // one page: a link target or a backup URL
)

// Hop is one response of the redirect chain.
type Hop struct {
	URL    string `json:"url"`
	Status int    `json:"status"`
}

// Result is what one check found.
type Result struct {
	Status  int           // the final HTTP status; 0 when no response came
	Cause   Cause         // CauseNone = OK
	Err     string        // the error, when no response came
	Method  string        // the method of the final request (HEAD or GET)
	Chain   []Hop         // the responses in order, the final one last
	Elapsed time.Duration // the whole check, retries included
}

// OK reports whether the check found the target working.
func (r Result) OK() bool { return r.Cause == CauseNone }

// classifyStatus judges a final HTTP status for a target of kind k. A host check only judges the site:
// any 4xx at the root proves it answers.
func classifyStatus(k Kind, status int) Cause {
	switch {
	case status >= 500:
		return CauseFailing
	case status < 400:
		return CauseNone
	case k == KindHost:
		return CauseNone
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests:
		return CauseUnverifiable
	default:
		return CauseGone
	}
}

// classifyError judges a request that got no response.
func classifyError(err error) Cause {
	if errors.Is(err, errTooManyRedirects) {
		return CauseFailing
	}
	return CauseUnreachable
}

// hardNetworkError reports an error that a GET retry wouldn't fix: the name doesn't resolve, the connection
// is refused or times out, TLS fails, or the guard refused the address. Anything else (a malformed answer to
// HEAD, a connection closed without one) is worth one GET.
func hardNetworkError(err error) bool {
	var dns *net.DNSError
	var ne net.Error
	var certInvalid x509.CertificateInvalidError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var verify *tls.CertificateVerificationError
	var recordHeader tls.RecordHeaderError
	var alert tls.AlertError
	switch {
	case errors.As(err, &dns),
		errors.Is(err, syscall.ECONNREFUSED),
		errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &ne) && ne.Timeout(),
		errors.As(err, &certInvalid), errors.As(err, &unknownCA), errors.As(err, &hostname),
		errors.As(err, &verify), errors.As(err, &recordHeader), errors.As(err, &alert),
		errors.Is(err, netguard.ErrBlocked),
		errors.Is(err, errTooManyRedirects):
		return true
	}
	return strings.Contains(err.Error(), "tls:")
}
