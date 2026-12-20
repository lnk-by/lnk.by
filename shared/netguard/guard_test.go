package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsPublicIPRanges(t *testing.T) {
	blocked := []string{
		// loopback
		"127.0.0.1", "127.255.255.254", "::1",
		// RFC1918, both edges of each range
		"10.0.0.0", "10.255.255.255", "172.16.0.0", "172.31.255.255", "192.168.0.0", "192.168.255.255",
		// link-local incl. the cloud metadata endpoint
		"169.254.0.1", "169.254.169.254", "fe80::1", "fe80::a9fe:a9fe",
		// IPv6 unique local
		"fc00::1", "fd12:3456::1",
		// unspecified
		"0.0.0.0", "::",
		// multicast
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff05::2",
		// IPv4-mapped IPv6 forms of private addresses
		"::ffff:127.0.0.1", "::ffff:10.1.2.3", "::ffff:169.254.169.254", "::ffff:192.168.1.1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		require.NotNil(t, ip, s)
		assert.False(t, IsPublicIP(ip), "%s must be refused", s)
	}
	public := []string{"8.8.8.8", "172.15.255.255", "172.32.0.0", "192.167.255.255", "192.169.0.0", "11.0.0.1", "169.253.255.255", "2001:4860:4860::8888", "2606:4700::1111"}
	for _, s := range public {
		assert.True(t, IsPublicIP(net.ParseIP(s)), "%s is public", s)
	}
}

// dial is the client's guarded DialContext.
func dial(t *testing.T) func(ctx context.Context, network, addr string) (net.Conn, error) {
	t.Helper()
	tr, ok := Client(time.Second).Transport.(*http.Transport)
	require.True(t, ok)
	require.NotNil(t, tr.DialContext)
	return tr.DialContext
}

func TestDialRefusesNonPublicAddresses(t *testing.T) {
	d := dial(t)
	for _, addr := range []string{
		"127.0.0.1:80", "[::1]:80", "10.0.0.1:443", "172.16.5.5:80", "192.168.1.1:80",
		"169.254.169.254:80", "[fe80::1]:80", "[fd00::1]:80", "0.0.0.0:80", "[::]:80", "[::ffff:127.0.0.1]:80",
		"localhost:80", // a name that resolves to loopback (from the hosts file, no DNS query)
	} {
		conn, err := d(context.Background(), "tcp", addr)
		if conn != nil {
			_ = conn.Close()
		}
		require.Error(t, err, addr)
		assert.Contains(t, err.Error(), "blocked non-public address", addr)
	}
}

func TestDialBadAddress(t *testing.T) {
	_, err := dial(t)(context.Background(), "tcp", "no-port")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "blocked")
}

// A public address passes the guard and reaches the real dialer; the context is already cancelled, so
// the dialer gives up before sending anything (no network traffic in the test).
func TestDialAllowsPublicAddress(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, addr := range []string{"192.0.2.1:80", "[2001:db8::1]:80"} {
		conn, err := dial(t)(ctx, "tcp", addr)
		if conn != nil {
			_ = conn.Close()
		}
		require.Error(t, err, addr)
		assert.NotContains(t, err.Error(), "blocked", addr)
		assert.True(t, errors.Is(err, context.Canceled), "%s: %v", addr, err)
	}
}

func TestClientIgnoresEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	tr := Client(time.Second).Transport.(*http.Transport)
	assert.Nil(t, tr.Proxy, "a proxy would hide the real destination from the guard")
}

func TestCheckRedirect(t *testing.T) {
	c := Client(time.Second)
	req := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		return &http.Request{URL: u}
	}
	via := func(n int) []*http.Request { return make([]*http.Request, n) }

	assert.NoError(t, c.CheckRedirect(req("https://example.com/a"), via(1)))
	assert.NoError(t, c.CheckRedirect(req("http://example.com/a"), via(2)))
	err := c.CheckRedirect(req("https://example.com/a"), via(3))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many redirects")
	for _, s := range []string{"ftp://example.com/x", "file:///etc/passwd", "gopher://example.com/"} {
		err := c.CheckRedirect(req(s), via(1))
		require.Error(t, err, s)
		assert.Contains(t, err.Error(), "unsupported redirect scheme", s)
	}
}

// publicFront makes the guarded client believe host "public.test" is a public site: requests to it go
// to an httptest server, every other request goes through the guarded transport unchanged.
type publicFront struct {
	guarded http.RoundTripper
	srv     *httptest.Server
	hits    atomic.Int32
}

func (p *publicFront) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() != "public.test" {
		return p.guarded.RoundTrip(r)
	}
	p.hits.Add(1)
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = "http", strings.TrimPrefix(p.srv.URL, "http://")
	return http.DefaultTransport.RoundTrip(r2)
}

func frontedClient(t *testing.T, h http.HandlerFunc) (*http.Client, *publicFront) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := Client(2 * time.Second)
	f := &publicFront{guarded: c.Transport, srv: srv}
	c.Transport = f
	return c, f
}

func TestRedirectToPrivateAddressIsRefused(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the private target must never be reached")
	}))
	defer internal.Close()
	for _, loc := range []string{internal.URL + "/secret", "http://169.254.169.254/latest/meta-data/", "http://[::1]:1/", "http://localhost:1/"} {
		c, f := frontedClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, loc, http.StatusFound)
		})
		resp, err := c.Get("http://public.test/start")
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err, loc)
		assert.Contains(t, err.Error(), "blocked non-public address", loc)
		assert.EqualValues(t, 1, f.hits.Load())
	}
}

func TestRedirectLimit(t *testing.T) {
	var n atomic.Int32
	c, f := frontedClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, fmt.Sprintf("http://public.test/hop%d", n.Add(1)), http.StatusFound)
	})
	resp, err := c.Get("http://public.test/start")
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many redirects")
	assert.EqualValues(t, 3, f.hits.Load(), "the first request and two redirects; the third redirect is refused")

	// a redirect to another scheme is refused before it is followed
	c, f = frontedClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "ftp://public.test/file", http.StatusFound)
	})
	resp, err = c.Get("http://public.test/start")
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported redirect scheme")
	assert.EqualValues(t, 1, f.hits.Load())
}

// Followed redirects within the limit still work.
func TestRedirectWithinLimit(t *testing.T) {
	c, _ := frontedClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/next", http.StatusFound)
		case "/next":
			http.Redirect(w, r, "http://public.test/done", http.StatusMovedPermanently)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})
	resp, err := c.Get("http://public.test/start")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestIsPublicIPSpecialPurposeRanges(t *testing.T) {
	for _, s := range []string{
		"0.1.2.3", "100.64.0.1", "100.100.100.200", "100.127.255.255", "192.0.0.8", "198.18.0.1", "198.19.255.255",
		"240.0.0.1", "255.255.255.255", "100::1", "2001::1", "fec0::1",
		"2002:7f00:0001::1",  // 6to4 of 127.0.0.1
		"2002:a9fe:a9fe::1",  // 6to4 of 169.254.169.254
		"64:ff9b::7f00:1",    // NAT64 of 127.0.0.1
		"64:ff9b::a9fe:a9fe", // NAT64 of 169.254.169.254
		"64:ff9b:1::a00:1",   // local NAT64 of 10.0.0.1
	} {
		assert.False(t, IsPublicIP(net.ParseIP(s)), "%s must be refused", s)
	}
	for _, s := range []string{"100.63.255.255", "100.128.0.0", "198.17.255.255", "198.20.0.0", "2002:0808:0808::1", "64:ff9b::808:808"} {
		assert.True(t, IsPublicIP(net.ParseIP(s)), "%s is public", s)
	}
}
