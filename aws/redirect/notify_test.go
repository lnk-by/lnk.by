package main

import (
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

func notifyRedirectRequest(hostHeader, domain string) events.APIGatewayV2HTTPRequest {
	req := events.APIGatewayV2HTTPRequest{Headers: map[string]string{}}
	if hostHeader != "" {
		req.Headers["host"] = hostHeader
	}
	req.RequestContext.DomainName = domain
	return req
}

// shortURLBase builds the short link that link.clicked / link.limit_reached notifications carry.
func TestNotifyShortURLBase(t *testing.T) {
	for _, tc := range []struct {
		name, env, host, domain, want string
	}{
		{"configured base wins", "https://lnk.by", "abc.execute-api.aws", "abc.execute-api.aws", "https://lnk.by"},
		{"trailing slashes trimmed", "https://go.example.com//", "x", "y", "https://go.example.com"},
		{"host header", "", "s.example.org", "abc.execute-api.aws", "https://s.example.org"},
		{"falls back to the API domain", "", "", "abc.execute-api.us-east-1.amazonaws.com", "https://abc.execute-api.us-east-1.amazonaws.com"},
		{"blank base is unset", "/", "s.example.org", "", "https://s.example.org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SHORT_URL_BASE", tc.env)
			if got := shortURLBase(notifyRedirectRequest(tc.host, tc.domain)); got != tc.want {
				t.Fatalf("shortURLBase = %q, want %q", got, tc.want)
			}
		})
	}
}
