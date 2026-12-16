package landingpage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// isPublicIP rejects loopback, private (RFC1918/ULA), link-local (incl. cloud metadata
// 169.254.169.254), unspecified and multicast — the SSRF guard for forwarding a form to a
// page-owner-configured URL. (Mirrors the preview fetcher's guard; kept local to avoid an import
// cycle, since preview already imports landingpage.)
func isPublicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast())
}

// forwardClient dials only public IPs (resolves the host itself so a DNS name can't point at a private
// address; redirects are re-checked since every dial passes through here).
func forwardClient() *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 12 * time.Second,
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
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				for _, ip := range ips {
					if !isPublicIP(ip) {
						return nil, fmt.Errorf("blocked non-public address %s", ip)
					}
				}
				return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
			},
		},
	}
}

// parseHeaders turns "Key: Value" lines into an http.Header. Blank lines and lines without a colon are
// skipped, so a stray line can't break the request.
func parseHeaders(raw string) http.Header {
	h := http.Header{}
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		i := strings.IndexByte(ln, ':')
		if i <= 0 {
			continue
		}
		if k := strings.TrimSpace(ln[:i]); k != "" {
			h.Add(k, strings.TrimSpace(ln[i+1:]))
		}
	}
	return h
}

// ForwardForm relays a form submission to the page-owner-configured URL, server-side and SSRF-guarded —
// so header secrets (API keys) never reach the visitor's browser and CORS doesn't apply. GET sends the
// fields as query params; POST (default) sends them form-encoded, or as JSON when the configured
// headers include Content-Type: application/json. Returns an error on a blocked/failed/≥400 request.
func ForwardForm(ctx context.Context, action, method, headersRaw string, values url.Values) error {
	return forwardRequest(ctx, forwardClient(), action, method, headersRaw, values)
}

// forwardRequest is ForwardForm with the HTTP client injected (tests pass a plain client, since the
// SSRF guard blocks the loopback address httptest serves on).
func forwardRequest(ctx context.Context, client *http.Client, action, method, headersRaw string, values url.Values) error {
	u, err := url.Parse(strings.TrimSpace(action))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid submit URL")
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodPost
	}
	headers := parseHeaders(headersRaw)

	var req *http.Request
	if method == http.MethodGet {
		q := u.Query()
		for k, vs := range values {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	} else {
		var body []byte
		if strings.Contains(strings.ToLower(headers.Get("Content-Type")), "application/json") {
			m := make(map[string]any, len(values))
			for k, vs := range values {
				if len(vs) == 1 {
					m[k] = vs[0]
				} else {
					m[k] = vs
				}
			}
			body, _ = json.Marshal(m)
		} else {
			body = []byte(values.Encode())
			if headers.Get("Content-Type") == "" {
				headers.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		}
		req, err = http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	}
	if err != nil {
		return err
	}
	for k, vs := range headers {
		req.Header[http.CanonicalHeaderKey(k)] = vs
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)) // drain (bounded) so the conn can be reused
	if resp.StatusCode >= 400 {
		return fmt.Errorf("target returned status %d", resp.StatusCode)
	}
	return nil
}
