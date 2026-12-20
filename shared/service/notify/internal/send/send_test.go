package send

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignAndVerify(t *testing.T) {
	body := []byte(`{"id":"e1"}`)
	now := time.Unix(1766239385, 0)
	sig := Sign("whsec_test", now.Unix(), body)
	// reference value: HMAC-SHA256("whsec_test", "1766239385.{\"id\":\"e1\"}")
	assert.Equal(t, "t=1766239385,v1=", sig[:len("t=1766239385,v1=")])
	assert.Len(t, strings.TrimPrefix(sig, "t=1766239385,v1="), 64)
	assert.True(t, Verify("whsec_test", sig, body, now, 5*time.Minute))
	assert.False(t, Verify("whsec_other", sig, body, now, 5*time.Minute), "wrong secret")
	assert.False(t, Verify("whsec_test", sig, []byte(`{"id":"e2"}`), now, 5*time.Minute), "tampered body")
	assert.False(t, Verify("whsec_test", sig, body, now.Add(10*time.Minute), 5*time.Minute), "too old")
	assert.False(t, Verify("whsec_test", "garbage", body, now, 5*time.Minute))
}

func TestBuild(t *testing.T) {
	now := time.Unix(1766239385, 0)
	m := Meta{EventID: "e1", EventType: "link.created", DeliveryID: "d1", Secret: "whsec_x"}
	body := []byte(`{"a":1}`)

	r, err := Build("generic", Target{URL: "https://example.com/hook", Method: "put", Headers: map[string]string{"X-Api-Key": "k"}}, body, m, now)
	require.NoError(t, err)
	assert.Equal(t, "PUT", r.Method)
	assert.Equal(t, "https://example.com/hook", r.URL)
	assert.Equal(t, "k", r.Header.Get("X-Api-Key"))
	assert.Equal(t, "e1", r.Header.Get(HeaderEvent))
	assert.Equal(t, "link.created", r.Header.Get(HeaderEventType))
	assert.Equal(t, "d1", r.Header.Get(HeaderDelivery))
	assert.Equal(t, Sign("whsec_x", now.Unix(), body), r.Header.Get(HeaderSignature))
	assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

	r, err = Build("slack", Target{URL: "https://hooks.slack.com/services/T/B/x"}, body, m, now)
	require.NoError(t, err)
	assert.Equal(t, "POST", r.Method)
	assert.Empty(t, r.Header.Get(HeaderSignature), "only generic webhooks are signed")

	r, err = Build("telegram", Target{BotToken: "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ", ChatID: "-100"}, body, m, now)
	require.NoError(t, err)
	assert.Equal(t, "https://api.telegram.org/bot123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ/sendMessage", r.URL)
}

func TestValidateTarget(t *testing.T) {
	assert.NoError(t, Target{URL: "https://hooks.slack.com/services/a"}.Validate("slack"))
	assert.Error(t, Target{URL: "http://hooks.slack.com/services/a"}.Validate("slack"), "https only")
	assert.NoError(t, Target{URL: "https://x.webhook.office.com/a"}.Validate("teams"))
	assert.NoError(t, Target{URL: "http://example.com/a"}.Validate("generic"))
	assert.Error(t, Target{URL: "ftp://example.com/a"}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Method: "GET"}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Headers: map[string]string{"Host": "x"}}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Headers: map[string]string{"Lnkby-Signature": "x"}}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Headers: map[string]string{"X-A": "a\r\nb"}}.Validate("generic"))
	assert.NoError(t, Target{BotToken: "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", ChatID: "-1001234567890"}.Validate("telegram"))
	assert.NoError(t, Target{BotToken: "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", ChatID: "@mychannel"}.Validate("telegram"))
	assert.Error(t, Target{BotToken: "nope", ChatID: "1"}.Validate("telegram"))
	assert.Error(t, Target{BotToken: "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw", ChatID: "x y"}.Validate("telegram"))
	assert.Error(t, Target{}.Validate("whatsapp"))
}

// TestRelayEncoding: the relay sends what the synchronous form forward used to (form, query, JSON).
func TestRelayEncoding(t *testing.T) {
	var method, contentType, auth, body, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, contentType, auth, query = r.Method, r.Header.Get("Content-Type"), r.Header.Get("Authorization"), r.URL.RawQuery
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()
	fields := map[string]any{"name": "Grace Hopper", "fruit": []any{"apple", "pear"}}
	do := func(rel Relay) {
		req, err := BuildRelay(rel, fields)
		require.NoError(t, err)
		res := Do(context.Background(), srv.Client(), req, time.Now)
		require.Equal(t, Success, res.Outcome, res.Error)
	}

	do(Relay{URL: srv.URL, Method: "POST", Headers: "Authorization: Bearer secret-123"})
	assert.Equal(t, "POST", method)
	assert.Contains(t, contentType, "application/x-www-form-urlencoded")
	assert.Equal(t, "Bearer secret-123", auth)
	assert.Contains(t, body, "name=Grace+Hopper")
	assert.Contains(t, body, "fruit=apple&fruit=pear")

	do(Relay{URL: srv.URL, Method: "GET"})
	assert.Equal(t, "GET", method)
	assert.Contains(t, query, "name=Grace+Hopper")
	assert.Empty(t, body)

	do(Relay{URL: srv.URL, Headers: "Content-Type: application/json"})
	assert.JSONEq(t, `{"name":"Grace Hopper","fruit":["apple","pear"]}`, body)

	_, err := BuildRelay(Relay{URL: "javascript:alert(1)"}, fields)
	assert.Error(t, err)
}

func TestDoClassifies(t *testing.T) {
	status, retryAfter := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(strings.Repeat("x", 2000)))
	}))
	defer srv.Close()
	req := &Request{Method: "POST", URL: srv.URL, Header: http.Header{}, Body: []byte("{}")}
	now := time.Now
	for _, c := range []struct {
		status int
		want   Outcome
	}{{200, Success}, {202, Success}, {204, Success}, {400, Permanent}, {401, Permanent}, {404, Permanent}, {410, Permanent}, {408, Retry}, {429, Retry}, {500, Retry}, {502, Retry}, {503, Retry}} {
		status = c.status
		res := Do(context.Background(), srv.Client(), req, now)
		assert.Equal(t, c.want, res.Outcome, "status %d", c.status)
		assert.Equal(t, c.status, res.StatusCode)
		if c.status != 204 {
			assert.LessOrEqual(t, len([]rune(res.Excerpt)), ExcerptLength+1)
		}
	}
	status, retryAfter = 429, "120"
	res := Do(context.Background(), srv.Client(), req, now)
	assert.Equal(t, 120*time.Second, res.RetryAfter)

	// no answer at all → retry
	srv.Close()
	res = Do(context.Background(), srv.Client(), req, now)
	assert.Equal(t, Retry, res.Outcome)
	assert.NotEmpty(t, res.Error)
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, 30*time.Second, RetryAfter("30", now))
	assert.Equal(t, 90*time.Second, RetryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now))
	assert.Zero(t, RetryAfter("", now))
	assert.Zero(t, RetryAfter("soon", now))
	assert.Zero(t, RetryAfter("-5", now))
}

func TestRedactsSecretsFromErrors(t *testing.T) {
	r := &Request{Method: "POST", URL: "http://127.0.0.1:1/bot123456:SECRETSECRETSECRETSECRET/sendMessage", Header: http.Header{}}
	res := Do(context.Background(), &http.Client{Timeout: time.Second}, r, time.Now)
	assert.NotContains(t, res.Error, "SECRET")
}
