package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	lambdasdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/shorturl"
	testdb "github.com/lnk.by/shared/test/db"
)

// The redirect lambda forwards a click's utm_* (and a QR scan's translation) to the target exactly as
// the standalone server does (docs/UTM.md). The stats lambda invoke goes to a local stub, never AWS.

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// utmStubLambda points the package's lambda client at a local stub that accepts any invoke, and
// returns the number of invokes it received.
func utmStubLambda(t *testing.T) *atomic.Int32 {
	t.Helper()
	var invokes atomic.Int32
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		invokes.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(stub.Close)
	prev := lambdaClient
	lambdaClient = lambdasdk.New(lambdasdk.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(stub.URL),
		Credentials:  aws.AnonymousCredentials{},
	})
	t.Cleanup(func() { lambdaClient = prev })
	return &invokes
}

func utmCreateLink(t *testing.T, body string) string {
	t.Helper()
	su, err := shorturl.CreateShortURL(context.Background(), []byte(body), nil, nil)
	require.NoError(t, err)
	return su.Key
}

func utmRedirect(t *testing.T, key, rawQuery string) events.APIGatewayV2HTTPResponse {
	t.Helper()
	q, _ := urlParseQueryMap(rawQuery)
	resp, err := redirect(context.Background(), events.APIGatewayV2HTTPRequest{
		RawPath:               "/go/" + key,
		RawQueryString:        rawQuery,
		QueryStringParameters: q,
		PathParameters:        map[string]string{service.IdParam: key},
		Headers:               map[string]string{"user-agent": "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0"},
	})
	require.NoError(t, err)
	return resp
}

// urlParseQueryMap mirrors API Gateway's single-valued QueryStringParameters.
func urlParseQueryMap(raw string) (map[string]string, error) {
	out := map[string]string{}
	v, err := url.ParseQuery(raw)
	for k := range v {
		out[k] = v.Get(k)
	}
	return out, err
}

func TestUTMPassthroughRedirectLambda(t *testing.T) {
	invokes := utmStubLambda(t)
	testdb.WithTables(t, []string{"shorturl", "qr_code", "total_count", "daily_count", "hourly_count"}, func() {
		on := utmCreateLink(t, `{"target":"https://example.com/p?a=1","utmPassthrough":"on"}`)
		off := utmCreateLink(t, `{"target":"https://example.com/off","utmPassthrough":"off"}`)
		inherit := utmCreateLink(t, `{"target":"https://example.com/inh"}`) // no org → default off

		resp := utmRedirect(t, on, "utm_source=newsletter&utm_campaign=spring&ref=x&via=y")
		require.Equal(t, http.StatusMovedPermanently, resp.StatusCode)
		assert.Equal(t, "https://example.com/p?a=1&utm_campaign=spring&utm_source=newsletter", resp.Headers["Location"])

		// a QR scan with a ref that isn't one of the link's codes: utm_medium only; qr itself isn't forwarded
		assert.Equal(t, "https://example.com/p?a=1&utm_medium=qr", utmRedirect(t, on, "qr=flyer").Headers["Location"])
		// a malformed query still forwards what parses
		assert.Equal(t, "https://example.com/p?a=1&utm_source=x", utmRedirect(t, on, "utm_source=x&bad=%zz").Headers["Location"])
		// no query: the target as is
		assert.Equal(t, "https://example.com/p?a=1", utmRedirect(t, on, "").Headers["Location"])

		assert.Equal(t, "https://example.com/off", utmRedirect(t, off, "utm_source=newsletter").Headers["Location"])
		assert.Equal(t, "https://example.com/inh", utmRedirect(t, inherit, "utm_source=newsletter").Headers["Location"])

		assert.Equal(t, int32(6), invokes.Load(), "every click is sent to the stats lambda")
	})
}
