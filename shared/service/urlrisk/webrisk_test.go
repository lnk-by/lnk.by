package urlrisk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func webRiskServer(t *testing.T, body string) *WebRisk {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &WebRisk{apiKey: "test-key", endpoint: srv.URL, client: srv.Client()}
}

func TestWebRiskListedIsMalicious(t *testing.T) {
	wr := webRiskServer(t, `{"threat":{"threatTypes":["SOCIAL_ENGINEERING"],"expireTime":"2099-01-01T00:00:00Z"}}`)
	u, _ := url.Parse("https://evil.example/login")
	v, err := wr.Check(context.Background(), u)
	require.NoError(t, err)
	assert.Equal(t, Malicious, v.Risk)
	assert.Equal(t, ScopeURL, v.Scope)
	assert.Contains(t, v.Reason, "phishing")
}

func TestWebRiskCleanIsSafe(t *testing.T) {
	wr := webRiskServer(t, `{}`)
	u, _ := url.Parse("https://example.com/")
	v, err := wr.Check(context.Background(), u)
	require.NoError(t, err)
	assert.Equal(t, Safe, v.Risk)
}

func TestWebRiskHTTPErrorIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	wr := &WebRisk{apiKey: "k", endpoint: srv.URL, client: srv.Client()}
	u, _ := url.Parse("https://example.com/")
	_, err := wr.Check(context.Background(), u)
	assert.Error(t, err) // the checker skips a detector that errors (fail-open per-detector)
}

func TestNewWebRiskFromEnvDisabledWithoutKey(t *testing.T) {
	t.Setenv("GOOGLE_WEB_RISK_API_KEY", "")
	_, ok := NewWebRiskFromEnv()
	assert.False(t, ok)
}
