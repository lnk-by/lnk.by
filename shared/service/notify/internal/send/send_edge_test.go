package send

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateTargetHeaderLimit(t *testing.T) {
	h := map[string]string{}
	for i := 0; i <= MaxHeaders; i++ {
		h[fmt.Sprintf("X-H%d", i)] = "v"
	}
	err := Target{URL: "https://example.com", Headers: h}.Validate("generic")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most")
	delete(h, "X-H0")
	assert.NoError(t, Target{URL: "https://example.com", Headers: h}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Headers: map[string]string{"X-Long": strings.Repeat("a", 4097)}}.Validate("generic"))
	assert.Error(t, Target{URL: "https://example.com", Headers: map[string]string{"Bad Name": "v"}}.Validate("generic"))
}

func TestBuildUnknownPreset(t *testing.T) {
	_, err := Build("whatsapp", Target{URL: "https://example.com"}, []byte(`{}`), Meta{}, time.Now())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown preset")
}

// Generic webhooks without a secret (none set) are sent unsigned rather than signed with "".
func TestBuildGenericWithoutSecret(t *testing.T) {
	r, err := Build("generic", Target{URL: "https://example.com"}, []byte(`{}`), Meta{EventID: "e"}, time.Now())
	require.NoError(t, err)
	assert.Empty(t, r.Header.Get(HeaderSignature))
	assert.Equal(t, "e", r.Header.Get(HeaderEvent))
}

func TestRelayEncodesFieldTypes(t *testing.T) {
	r, err := BuildRelay(Relay{URL: "https://example.com/f", Method: "GET"}, map[string]any{
		"s": "one", "list": []string{"a", "b"}, "anys": []any{"x", 2}, "n": 3, "yes": true,
	})
	require.NoError(t, err)
	u, err := url.Parse(r.URL)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, "one", q.Get("s"))
	assert.Equal(t, []string{"a", "b"}, q["list"])
	assert.Equal(t, []string{"x", "2"}, q["anys"])
	assert.Equal(t, "3", q.Get("n"))
	assert.Equal(t, "true", q.Get("yes"))
}

func TestDoRefusesAnInvalidRequest(t *testing.T) {
	res := Do(context.Background(), http.DefaultClient, &Request{Method: "BAD METHOD", URL: "https://example.com/hook/secret-path", Header: http.Header{}}, time.Now)
	assert.Equal(t, Permanent, res.Outcome)
	assert.Contains(t, res.Error, "invalid request")
	assert.NotContains(t, res.Error, "secret-path")
}

func TestMaskURL(t *testing.T) {
	assert.Equal(t, "https://hooks.slack.com/…", MaskURL("https://hooks.slack.com/services/T/B/secret"))
	assert.Equal(t, "…", MaskURL("not a url"))
	assert.Equal(t, "…", MaskURL("://bad"))
}

func TestExcerpt(t *testing.T) {
	assert.Equal(t, "ok", excerpt([]byte("  ok \n")))
	assert.Equal(t, "a\uFFFDb", excerpt([]byte("a\xffb")), "invalid UTF-8 is replaced")
	long := excerpt([]byte(strings.Repeat("é", ExcerptLength+10)))
	assert.Equal(t, ExcerptLength+1, len([]rune(long)))
	assert.True(t, strings.HasSuffix(long, "…"))
}
