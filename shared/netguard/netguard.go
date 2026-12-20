// Package netguard is the SSRF guard for server-side requests to user-configured URLs (form relays,
// notification webhooks): an HTTP client that dials public addresses only.
package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"
)

// IsPublicIP rejects loopback, private (RFC1918/ULA), link-local (incl. cloud metadata
// 169.254.169.254), unspecified and multicast addresses.
func IsPublicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast())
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
			Proxy: nil, // never through an environment proxy: the guard must see the real destination
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				if len(ips) == 0 {
					return nil, fmt.Errorf("no address for %s", host)
				}
				for _, ip := range ips {
					if !IsPublicIP(ip) {
						return nil, fmt.Errorf("blocked non-public address %s", ip)
					}
				}
				return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: timeout,
		},
	}
}
