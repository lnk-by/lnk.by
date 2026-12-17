package httpapi

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

// TestConfigureTrustedProxies pins the deployment-config behavior that is otherwise only observable
// end-to-end behind a real proxy: how TRUSTED_PROXIES / TRUSTED_PLATFORM decide the client IP, and —
// most importantly — that the default refuses to believe a client-supplied X-Forwarded-For (the
// spoofing guarantee for a bare instance).
func TestConfigureTrustedProxies(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const cfHeader = "CF-Connecting-IP"
	cases := []struct {
		name     string
		proxies  string // TRUSTED_PROXIES
		platform string // TRUSTED_PLATFORM
		peer     string // socket RemoteAddr
		xff      string // X-Forwarded-For header
		cfip     string // CF-Connecting-IP header
		want     string
	}{
		{name: "default trusts no proxy, XFF ignored", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "10.1.2.3"},
		{name: "none is explicit default", proxies: "none", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "10.1.2.3"},
		{name: "all trusts the forwarded client", proxies: "all", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "1.2.3.4"},
		{name: "star is all", proxies: "*", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "1.2.3.4"},
		{name: "matching CIDR trusts the proxy hop", proxies: "10.0.0.0/8", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "1.2.3.4"},
		{name: "CIDR walks the chain past trusted hops", proxies: "10.0.0.0/8", peer: "10.1.2.3:5555", xff: "1.2.3.4, 10.9.9.9", want: "1.2.3.4"},
		{name: "non-matching CIDR falls back to peer", proxies: "192.168.0.0/16", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "10.1.2.3"},
		{name: "garbage CIDR is safe (trust none)", proxies: "not-a-cidr", peer: "10.1.2.3:5555", xff: "1.2.3.4", want: "10.1.2.3"},
		{name: "platform cloudflare reads its header", platform: "cloudflare", peer: "10.1.2.3:5555", xff: "1.2.3.4", cfip: "9.9.9.9", want: "9.9.9.9"},
		{name: "platform raw header name", platform: cfHeader, peer: "10.1.2.3:5555", cfip: "9.9.9.9", want: "9.9.9.9"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tc.proxies)
			t.Setenv("TRUSTED_PLATFORM", tc.platform)

			router := gin.New()
			configureTrustedProxies(router)
			var got string
			router.GET("/", func(c *gin.Context) { got = c.ClientIP() })

			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.peer
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.cfip != "" {
				req.Header.Set(cfHeader, tc.cfip)
			}
			router.ServeHTTP(httptest.NewRecorder(), req)

			assert.Equal(t, tc.want, got)
		})
	}
}
