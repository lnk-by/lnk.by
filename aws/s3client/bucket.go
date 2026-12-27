package s3client

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Bucket is a client for one bucket, independent of the package-level page-store bucket (S3_BUCKET): e.g.
// the audit archive, which belongs in its own bucket with its own retention (docs/AUDIT.md). Bodies are
// streamed, never held in memory.
type Bucket struct {
	client *s3.Client
	name   string
}

// NewBucket connects to bucket in AWS_REGION with the default credential chain.
func NewBucket(ctx context.Context, bucket string) (*Bucket, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(os.Getenv("AWS_REGION")))
	if err != nil {
		return nil, fmt.Errorf("unable to load the AWS SDK config: %w", err)
	}
	return &Bucket{client: s3.NewFromConfig(cfg), name: bucket}, nil
}

// Name is the bucket's name.
func (b *Bucket) Name() string { return b.name }

// Put uploads body (size bytes) to key. A seekable body (a file) is read twice by request signing, not
// buffered.
func (b *Bucket) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	in := &s3.PutObjectInput{
		Bucket:        aws.String(b.name),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
	}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}
	if _, err := b.client.PutObject(ctx, in); err != nil {
		return fmt.Errorf("uploading s3://%s/%s: %w", b.name, key, err)
	}
	return nil
}

// Open streams the object at key; the caller closes it.
func (b *Bucket) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(b.name), Key: aws.String(key)})
	if err != nil {
		return nil, fmt.Errorf("reading s3://%s/%s: %w", b.name, key, err)
	}
	return out.Body, nil
}
