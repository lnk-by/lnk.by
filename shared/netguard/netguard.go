// Package netguard is the SSRF guard for server-side requests to user-configured URLs (form relays,
// notification webhooks): an HTTP client that dials public addresses only.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// IsPublicIP rejects loopback, private (RFC1918/ULA), link-local (incl. cloud metadata
// 169.254.169.254), unspecified and multicast addresses.
func IsPublicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	for _, p := range nonPublicPrefixes {
		if p.Contains(addr) {
			return false
		}
	}
	// IPv6 forms that carry an IPv4 address (6to4, NAT64): judge the embedded IPv4 address.
	if addr.Is6() {
		b := addr.As16()
		switch {
		case sixToFour.Contains(addr):
			return IsPublicIP(net.IPv4(b[2], b[3], b[4], b[5]))
		case nat64.Contains(addr), nat64Local.Contains(addr):
			return IsPublicIP(net.IPv4(b[12], b[13], b[14], b[15]))
		}
	}
	return true
}

var (
	sixToFour  = netip.MustParsePrefix("2002::/16")
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	// Special-purpose ranges the net.IP predicates above don't cover (IANA special-purpose registries).
	nonPublicPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
		netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT; also some cloud metadata (100.100.100.200)
		netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
		netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
		netip.MustParsePrefix("240.0.0.0/4"),   // reserved, incl. broadcast
		netip.MustParsePrefix("100::/64"),      // discard-only
		netip.MustParsePrefix("2001::/32"),     // Teredo (embeds an obfuscated IPv4 address)
		netip.MustParsePrefix("fec0::/10"),     // deprecated site-local
	}
)

// ErrBlocked is the error of a dial the guard refused (its message names the address).
var ErrBlocked = errors.New("blocked non-public address")

// Resolver looks up a host's addresses (net.DefaultResolver.LookupIP in production; tests inject a fake).
type Resolver func(ctx context.Context, network, host string) ([]net.IP, error)

// GuardedDial returns a DialContext that resolves the host itself and dials only when allow accepts every
// address the name resolves to (IsPublicIP when allow is nil), so a DNS name can't point a request at a
// private address. lookup nil = net.DefaultResolver.
func GuardedDial(d *net.Dialer, lookup Resolver, allow func(net.IP) bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if allow == nil {
		allow = IsPublicIP
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIP
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := lookup(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no address for %s", host)
		}
		for _, ip := range ips {
			if !allow(ip) {
				return nil, fmt.Errorf("%w %s", ErrBlocked, ip)
			}
		}
		return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
	}
}

// Client returns an HTTP client that dials only public IPs: it resolves the host itself, so a DNS name
// can't point at a private address, and every redirect hop dials through the same check. At most 3
// redirects, http/https only. timeout bounds the whole request.
func Client(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy:                 nil, // never through an environment proxy: the guard must see the real destination
			DialContext:           GuardedDial(d, nil, IsPublicIP),
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
	}
}
