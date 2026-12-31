package linkhealth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/lnk.by/shared/netguard"
)

// MaxRedirects bounds the redirect chain a check follows.
const MaxRedirects = 5

// bodyLimit is the most of a GET response body a check reads (then the connection is reused or closed).
const bodyLimit = 64 << 10

const (
	// checkUserAgent identifies the checker to sites (the first, polite attempt).
	checkUserAgent = "Mozilla/5.0 (compatible; lnkby-linkcheck/1.0; +https://lnk.by)"
	// browserUserAgent is the retry of a 401/403/429: many sites refuse bots and HEAD but serve browsers.
	browserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var errTooManyRedirects = errors.New("too many redirects")

// Checker runs checks. One Checker (one transport) is shared by every check of a node, so connections and
// TLS sessions to a host are reused across checks and rounds.
type Checker struct {
	client *http.Client
}

// CheckerOptions configure NewChecker.
type CheckerOptions struct {
	Timeout time.Duration // per request (default 10s)
	// AllowInternal also dials loopback and private addresses (an intranet deployment that allows internal link
	// targets); link-local (cloud metadata), multicast and reserved addresses are always refused.
	AllowInternal bool
	// Transport replaces the guarded transport (tests: a transport to httptest servers or failing on demand).
	Transport http.RoundTripper
	// Resolver replaces DNS for the guarded transport (tests).
	Resolver netguard.Resolver
}

// NewChecker builds a checker over the SSRF-guarded transport (docs/LINK_HEALTH.md, "SSRF").
func NewChecker(o CheckerOptions) *Checker {
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	rt := o.Transport
	if rt == nil {
		allow := netguard.IsPublicIP
		if o.AllowInternal {
			allow = allowInternal
		}
		rt = &http.Transport{
			Proxy:                 nil, // never through an environment proxy: the guard must see the real destination
			DialContext:           netguard.GuardedDial(&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}, o.Resolver, allow),
			MaxIdleConns:          256,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: o.Timeout,
		}
	}
	return &Checker{client: &http.Client{
		Timeout:   o.Timeout,
		Transport: rt,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return errTooManyRedirects
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}}
}

// allowInternal is the guard of an intranet deployment: public, loopback and private addresses.
func allowInternal(ip net.IP) bool {
	return netguard.IsPublicIP(ip) || ip.IsLoopback() || ip.IsPrivate()
}

// Check checks one target: HEAD, GET when HEAD fails (a failing status or an odd error), and a browser-like GET when the
// answer is 401/403/429; then the final answer is classified (classifyStatus / classifyError).
func (c *Checker) Check(ctx context.Context, k Kind, target string) Result {
	start := time.Now()
	res := c.do(ctx, http.MethodHead, target, false)
	switch {
	case res.err != nil && !hardNetworkError(res.err):
		res = c.do(ctx, http.MethodGet, target, false)
	case res.err == nil && classifyStatus(k, res.status) != CauseNone:
		// HEAD failed with a status: many servers and frameworks answer HEAD on a GET-only route with
		// 404/405/501 (or a 5xx), so a failure is confirmed with GET before it counts.
		res = c.do(ctx, http.MethodGet, target, false)
	}
	if res.err == nil && (res.status == http.StatusUnauthorized || res.status == http.StatusForbidden || res.status == http.StatusTooManyRequests) {
		res = c.do(ctx, http.MethodGet, target, true)
	}
	out := Result{Status: res.status, Method: res.method, Chain: res.chain, Elapsed: time.Since(start)}
	if res.err != nil {
		out.Cause, out.Err = classifyError(res.err), errText(res.err)
		return out
	}
	out.Cause = classifyStatus(k, res.status)
	return out
}

type attempt struct {
	method string
	status int
	chain  []Hop
	err    error
}

func (c *Checker) do(ctx context.Context, method, target string, browser bool) attempt {
	a := attempt{method: method}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		a.err = err
		return a
	}
	if browser {
		req.Header.Set("User-Agent", browserUserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	} else {
		req.Header.Set("User-Agent", checkUserAgent)
		req.Header.Set("Accept", "*/*")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		a.err = err
		return a
	}
	defer func() { _ = resp.Body.Close() }()
	if method == http.MethodGet {
		_, _ = io.CopyN(io.Discard, resp.Body, bodyLimit)
	}
	a.status, a.chain = resp.StatusCode, chainOf(resp)
	return a
}

// chainOf lists the responses that led to resp (each redirect's request keeps the response that caused it).
func chainOf(resp *http.Response) []Hop {
	var rev []Hop
	for r := resp; r != nil; {
		rev = append(rev, Hop{URL: r.Request.URL.String(), Status: r.StatusCode})
		if r.Request.Response == nil {
			break
		}
		r = r.Request.Response
	}
	out := make([]Hop, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

// errText is a short, stable description of a failed request (shown as the cause's detail).
func errText(err error) string {
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		if dns.IsNotFound {
			return "the domain does not resolve"
		}
		return "DNS lookup failed"
	case errors.Is(err, netguard.ErrBlocked):
		return "blocked address (not a public site)"
	case errors.Is(err, errTooManyRedirects):
		return "too many redirects"
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return "timed out"
	}
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
