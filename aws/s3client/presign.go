package s3client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Direct uploads (docs/UPLOADS.md, "Direct uploads (S3)"): the browser PUTs a file straight to the page-store
// bucket with a short-lived presigned URL, signed with the API lambda's own role credentials, so the file
// never passes through API Gateway (whose request body is capped at ~6 MB).

// PresignedPut is a presigned PUT: the URL and the headers the client must send with it.
type PresignedPut struct {
	URL     string
	Headers map[string]string // signed headers the client sets itself (Content-Type); Host and Content-Length are set by the browser
}

// PresignPut presigns a PUT of exactly size bytes of contentType to key, valid for ttl. Content-Length and
// Content-Type are signed, so S3 refuses a body of another size or type.
func PresignPut(ctx context.Context, key string, size int64, contentType string, ttl time.Duration) (PresignedPut, error) {
	return presignPut(ctx, s3Client, s3Bucket, key, size, contentType, ttl)
}

func presignPut(ctx context.Context, client *s3.Client, bucket, key string, size int64, contentType string, ttl time.Duration) (PresignedPut, error) {
	if client == nil {
		return PresignedPut{}, errors.New("the S3 client is not initialized")
	}
	in := &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		ContentLength: aws.Int64(size),
	}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	// No checksum in the URL: the browser can't compute the SDK's CRC32 header, and Content-Length is signed.
	pc := s3.NewPresignClient(client, s3.WithPresignExpires(ttl), s3.WithPresignClientFromClientOptions(func(o *s3.Options) {
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	}))
	req, err := pc.PresignPutObject(ctx, in)
	if err != nil {
		return PresignedPut{}, fmt.Errorf("presigning PUT s3://%s/%s: %w", bucket, key, err)
	}
	return PresignedPut{URL: req.URL, Headers: clientHeaders(req.SignedHeader)}, nil
}

// clientHeaders are the signed headers a browser must set: not Host or Content-Length, which it sets itself
// (and may not set by hand).
func clientHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		switch strings.ToLower(k) {
		case "host", "content-length":
			continue
		}
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

// Size is the size of the object at key (HeadObject); found is false when there is none.
func Size(ctx context.Context, key string) (size int64, found bool, err error) {
	if s3Client == nil {
		return 0, false, errors.New("the S3 client is not initialized")
	}
	out, err := s3Client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s3Bucket), Key: aws.String(key)})
	if err != nil {
		var notFound *types.NotFound
		var noSuchKey *types.NoSuchKey
		if errors.As(err, &notFound) || errors.As(err, &noSuchKey) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("reading the size of s3://%s/%s: %w", s3Bucket, key, err)
	}
	return aws.ToInt64(out.ContentLength), true, nil
}
