package main

import (
	"encoding/base64"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"github.com/lnk.by/shared/service/linkpassword"
)

// stdlib-only on purpose: the aws module doesn't depend on testify.

func TestRequestCookie(t *testing.T) {
	name := linkpassword.CookieName("abc")
	req := events.APIGatewayV2HTTPRequest{Cookies: []string{"other=1", name + "=v1.2.3.sig"}}
	for _, tc := range []struct {
		req  events.APIGatewayV2HTTPRequest
		name string
		want string
	}{
		{req, name, "v1.2.3.sig"},
		{req, linkpassword.CookieName("abd"), ""},
		{events.APIGatewayV2HTTPRequest{}, name, ""},
	} {
		if got := requestCookie(tc.req, tc.name); got != tc.want {
			t.Errorf("requestCookie(%v, %q) = %q, want %q", tc.req.Cookies, tc.name, got, tc.want)
		}
	}
}

func TestFormPassword(t *testing.T) {
	enc := base64.StdEncoding.EncodeToString([]byte("x=1&password=s%C3%A9same"))
	for _, tc := range []struct {
		req  events.APIGatewayV2HTTPRequest
		want string
	}{
		{events.APIGatewayV2HTTPRequest{Body: "password=p%40ss+word"}, "p@ss word"},
		{events.APIGatewayV2HTTPRequest{Body: enc, IsBase64Encoded: true}, "sésame"},
		{events.APIGatewayV2HTTPRequest{Body: "!!", IsBase64Encoded: true}, ""},
		{events.APIGatewayV2HTTPRequest{}, ""},
	} {
		if got := formPassword(tc.req); got != tc.want {
			t.Errorf("formPassword(%q) = %q, want %q", tc.req.Body, got, tc.want)
		}
	}
}
