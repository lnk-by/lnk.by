package linkhealth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/netguard"
)

// fakeDNS resolves the names in m (to 127.0.0.1, an httptest server) and fails every other name as not found.
func fakeDNS(names ...string) netguard.Resolver {
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	return func(ctx context.Context, network, host string) ([]net.IP, error) {
		if ip := net.ParseIP(host); ip != nil {
			return []net.IP{ip}, nil
		}
		if known[host] {
			return []net.IP{net.ParseIP("127.0.0.1")}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
}

// site is an httptest server reached as http://<name>:<port>/ through the guarded transport (internal allowed,
// so the loopback test server is reachable; the fake resolver keeps the checker off the real DNS).
func site(t *testing.T, h http.HandlerFunc, names ...string) (*Checker, func(name, path string) string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	c := NewChecker(CheckerOptions{Timeout: 2 * time.Second, AllowInternal: true, Resolver: fakeDNS(names...)})
	return c, func(name, path string) string { return "http://" + name + ":" + port + path }
}

func TestCheckStatuses(t *testing.T) {
	c, u := site(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(200)
		case "/missing":
			w.WriteHeader(404)
		case "/gone":
			w.WriteHeader(410)
		case "/teapot":
			w.WriteHeader(418)
		case "/broken":
			w.WriteHeader(503)
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		}
	}, "site.test")
	ctx := context.Background()
	cases := []struct {
		path   string
		kind   Kind
		status int
		cause  Cause
	}{
		{"/ok", KindURL, 200, CauseNone},
		{"/missing", KindURL, 404, CauseGone},
		{"/gone", KindURL, 410, CauseGone},
		{"/teapot", KindURL, 418, CauseGone},
		{"/broken", KindURL, 503, CauseFailing},
		{"/missing", KindHost, 404, CauseNone}, // a host check: the site answers
		{"/broken", KindHost, 503, CauseFailing},
	}
	for _, tc := range cases {
		r := c.Check(ctx, tc.kind, u("site.test", tc.path))
		assert.Equal(t, tc.status, r.Status, tc.path)
		assert.Equal(t, tc.cause, r.Cause, "%s %s", tc.kind, tc.path)
		if tc.cause == CauseNone {
			assert.Equal(t, http.MethodHead, r.Method, tc.path)
		} else {
			assert.Equal(t, http.MethodGet, r.Method, "a failed HEAD is confirmed with GET: %s", tc.path)
		}
	}
	r := c.Check(ctx, KindURL, u("site.test", "/redirect"))
	require.True(t, r.OK())
	require.Len(t, r.Chain, 2)
	assert.Equal(t, 302, r.Chain[0].Status)
	assert.Equal(t, u("site.test", "/ok"), r.Chain[1].URL)
	assert.Equal(t, 200, r.Chain[1].Status)
}

func TestCheckFallsBackToGET(t *testing.T) {
	var gets atomic.Int32
	c, u := site(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		gets.Add(1)
		_, _ = w.Write([]byte(strings.Repeat("x", 100<<10))) // more than the body limit
	}, "site.test")
	r := c.Check(context.Background(), KindURL, u("site.test", "/"))
	assert.True(t, r.OK())
	assert.Equal(t, http.MethodGet, r.Method)
	assert.EqualValues(t, 1, gets.Load())
}

func TestCheckRetriesBotWallsLikeABrowser(t *testing.T) {
	c, u := site(t, func(w http.ResponseWriter, r *http.Request) {
		browser := strings.Contains(r.UserAgent(), "Chrome") && strings.Contains(r.Header.Get("Accept"), "text/html")
		switch r.URL.Path {
		case "/cloudflare": // refuses bots, serves browsers
			if !browser {
				w.WriteHeader(403)
				return
			}
			w.WriteHeader(200)
		case "/login":
			w.WriteHeader(401)
		case "/busy":
			w.WriteHeader(429)
		}
	}, "site.test")
	ctx := context.Background()
	r := c.Check(ctx, KindURL, u("site.test", "/cloudflare"))
	assert.True(t, r.OK())
	assert.Equal(t, http.MethodGet, r.Method)
	for _, p := range []string{"/login", "/busy"} {
		r = c.Check(ctx, KindURL, u("site.test", p))
		assert.Equal(t, CauseUnverifiable, r.Cause, p)
		assert.False(t, r.Cause.Failover())
	}
}

func TestCheckNetworkFailures(t *testing.T) {
	ctx := context.Background()

	// the name doesn't resolve
	c, u := site(t, func(w http.ResponseWriter, r *http.Request) {}, "site.test")
	r := c.Check(ctx, KindHost, u("nowhere.test", "/"))
	assert.Equal(t, CauseUnreachable, r.Cause)
	assert.Equal(t, "the domain does not resolve", r.Err)
	assert.Zero(t, r.Status)

	// connection refused: a port nobody listens on
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	r = c.Check(ctx, KindHost, "http://site.test:"+strings.Split(addr, ":")[1]+"/")
	assert.Equal(t, CauseUnreachable, r.Cause)

	// timeout
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(1500 * time.Millisecond) }))
	defer slow.Close()
	quick := NewChecker(CheckerOptions{Timeout: 300 * time.Millisecond, AllowInternal: true, Resolver: fakeDNS("slow.test")})
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(slow.URL, "http://"))
	r = quick.Check(ctx, KindURL, "http://slow.test:"+port+"/")
	assert.Equal(t, CauseUnreachable, r.Cause)
	assert.Equal(t, "timed out", r.Err)

	// a redirect loop
	loop, lu := site(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Path+"x", http.StatusFound)
	}, "loop.test")
	r = loop.Check(ctx, KindURL, lu("loop.test", "/a"))
	assert.Equal(t, CauseFailing, r.Cause)
	assert.Equal(t, "too many redirects", r.Err)
}

// The production checker (no internal addresses) never reaches loopback or private addresses, even through a
// redirect or a name resolving to one.
func TestCheckRefusesPrivateAddresses(t *testing.T) {
	var hits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer internal.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(internal.URL, "http://"))
	c := NewChecker(CheckerOptions{Timeout: time.Second, Resolver: fakeDNS("evil.test")})
	ctx := context.Background()
	for _, target := range []string{internal.URL + "/", "http://evil.test:" + port + "/", "http://169.254.169.254/latest/meta-data/"} {
		r := c.Check(ctx, KindURL, target)
		assert.Equal(t, CauseUnreachable, r.Cause, target)
		assert.Equal(t, "blocked address (not a public site)", r.Err, target)
	}
	assert.Zero(t, hits.Load())

	// with internal addresses allowed, cloud metadata (link-local) is still refused
	ic := NewChecker(CheckerOptions{Timeout: time.Second, AllowInternal: true})
	r := ic.Check(ctx, KindURL, "http://169.254.169.254/latest/meta-data/")
	assert.Equal(t, "blocked address (not a public site)", r.Err)
	assert.True(t, allowInternal(net.ParseIP("10.1.2.3")))
	assert.False(t, allowInternal(net.ParseIP("169.254.169.254")))
}

// rtFunc is a RoundTripper from a function.
type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A server whose GET-only routes answer HEAD with 404 (gin does) is up as far as GET says.
func TestCheckConfirmsHEADFailureWithGET(t *testing.T) {
	c, u := site(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}, "site.test")
	r := c.Check(context.Background(), KindURL, u("site.test", "/config"))
	assert.True(t, r.OK())
	assert.Equal(t, http.MethodGet, r.Method)
}

func TestCheckRetriesOddHEADFailureWithGET(t *testing.T) {
	var methods []string
	c := NewChecker(CheckerOptions{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		methods = append(methods, r.Method)
		if r.Method == http.MethodHead {
			return nil, errors.New("malformed HTTP response")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody, Request: r}, nil
	})})
	r := c.Check(context.Background(), KindURL, "https://odd.test/")
	assert.True(t, r.OK())
	assert.Equal(t, []string{http.MethodHead, http.MethodGet}, methods)

	// a hard network error is not retried
	methods = nil
	c = NewChecker(CheckerOptions{Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
		methods = append(methods, r.Method)
		return nil, &net.OpError{Op: "dial", Err: &net.DNSError{Err: "server misbehaving", Name: "x"}}
	})})
	r = c.Check(context.Background(), KindURL, "https://dns.test/")
	assert.Equal(t, CauseUnreachable, r.Cause)
	assert.Equal(t, "DNS lookup failed", r.Err)
	assert.Equal(t, []string{http.MethodHead}, methods)

	// a bad URL
	r = c.Check(context.Background(), KindURL, "http://bad host/")
	assert.Equal(t, CauseUnreachable, r.Cause)
}

func TestHardNetworkError(t *testing.T) {
	assert.True(t, hardNetworkError(context.DeadlineExceeded))
	assert.True(t, hardNetworkError(fmt.Errorf("x: %w", netguard.ErrBlocked)))
	assert.True(t, hardNetworkError(errors.New("remote error: tls: handshake failure")))
	assert.False(t, hardNetworkError(errors.New("EOF")))
	assert.Equal(t, strings.Repeat("e", 200), errText(errors.New(strings.Repeat("e", 300))))
}

func TestClassifyStatus(t *testing.T) {
	assert.Equal(t, CauseNone, classifyStatus(KindURL, 204))
	assert.Equal(t, CauseNone, classifyStatus(KindURL, 304))
	assert.Equal(t, CauseUnverifiable, classifyStatus(KindURL, 403))
	assert.Equal(t, CauseNone, classifyStatus(KindHost, 403))
	assert.Equal(t, CauseFailing, classifyStatus(KindHost, 500))
	assert.True(t, CauseGone.Failover())
	assert.False(t, CauseNone.Failover())
}
