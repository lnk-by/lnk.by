package s3client

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The presigned PUT of a direct upload signs Content-Length and Content-Type (so S3 refuses a body other
// than the declared one), expires as asked, carries no checksum the browser could not compute, and tells
// the client only the headers it must set itself. Signed offline with static credentials: no AWS call.
func TestPresignPut(t *testing.T) {
	client := s3.New(s3.Options{
		Region:      "eu-west-1",
		Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", "session-token"),
	})
	p, err := presignPut(context.Background(), client, "bucket-x", "uploads/staging/org/id", 12345, "image/png", 15*time.Minute)
	require.NoError(t, err)

	u, err := url.Parse(p.URL)
	require.NoError(t, err)
	assert.Contains(t, u.Host, "bucket-x")
	assert.Equal(t, "/uploads/staging/org/id", u.Path)
	q := u.Query()
	signed := strings.Split(q.Get("X-Amz-SignedHeaders"), ";")
	assert.Contains(t, signed, "content-length")
	assert.Contains(t, signed, "content-type")
	assert.Contains(t, signed, "host")
	assert.Equal(t, "900", q.Get("X-Amz-Expires"))
	assert.Equal(t, "session-token", q.Get("X-Amz-Security-Token"), "the role's session token goes with the URL")
	for k := range q {
		assert.NotContains(t, strings.ToLower(k), "checksum", "no checksum in the URL")
	}
	for _, h := range signed {
		assert.NotContains(t, h, "checksum")
	}
	assert.Equal(t, map[string]string{"Content-Type": "image/png"}, p.Headers)

	_, err = presignPut(context.Background(), nil, "b", "k", 1, "", time.Minute)
	assert.Error(t, err, "no client")
}
