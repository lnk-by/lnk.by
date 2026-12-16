package landingpage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForwardForm(t *testing.T) {
	var method, contentType, auth, body, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, contentType, auth, query = r.Method, r.Header.Get("Content-Type"), r.Header.Get("Authorization"), r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx := context.Background()
	vals := url.Values{"name": {"Grace Hopper"}, "fruit": {"apple", "pear"}}

	// POST, form-encoded by default, with a configured header
	require.NoError(t, forwardRequest(ctx, srv.Client(), srv.URL, "POST", "Authorization: Bearer secret-123", vals))
	assert.Equal(t, "POST", method)
	assert.Contains(t, contentType, "application/x-www-form-urlencoded")
	assert.Equal(t, "Bearer secret-123", auth)
	assert.Contains(t, body, "name=Grace+Hopper")

	// GET sends the fields as query params, no body
	require.NoError(t, forwardRequest(ctx, srv.Client(), srv.URL, "GET", "", vals))
	assert.Equal(t, "GET", method)
	assert.Contains(t, query, "name=Grace+Hopper")

	// A JSON Content-Type header switches the body to JSON (single value → string, multi → array)
	require.NoError(t, forwardRequest(ctx, srv.Client(), srv.URL, "POST", "Content-Type: application/json", vals))
	assert.Contains(t, contentType, "application/json")
	assert.Contains(t, body, `"name":"Grace Hopper"`)
	assert.Contains(t, body, `"fruit":["apple","pear"]`)

	// A target that errors surfaces an error
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer bad.Close()
	assert.Error(t, forwardRequest(ctx, bad.Client(), bad.URL, "POST", "", vals))

	// SSRF guard: the real ForwardForm (public client) must refuse the loopback address httptest uses
	assert.Error(t, ForwardForm(ctx, srv.URL, "POST", "", vals))
	// …and an obviously-invalid URL
	assert.Error(t, ForwardForm(ctx, "not-a-url", "POST", "", vals))
}
