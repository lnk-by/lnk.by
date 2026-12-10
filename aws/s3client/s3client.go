package s3client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var s3Client *s3.Client
var s3Bucket string

func InitializeFromEnvironment(ctx context.Context) {
	region := os.Getenv("AWS_REGION")
	s3Bucket = os.Getenv("S3_BUCKET")
	slog.Info("Connection to S3", "region", region, "bucket", s3Bucket)
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		slog.Error("unable to load SDK config", "error", err)
		os.Exit(1)
	}
	s3Client = s3.NewFromConfig(cfg)
}

func PutString(ctx context.Context, path string, content string) error {
	putInput := &s3.PutObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(path),
		Body:   strings.NewReader(content),
	}

	_, err := s3Client.PutObject(ctx, putInput)
	return err
}

func GetString(ctx context.Context, path string) (string, error) {
	output, err := s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(path),
	})
	if err != nil {
		var noSuchKey *types.NoSuchKey
		if ok := errors.As(err, &noSuchKey); ok {
			return "", fmt.Errorf("object %q not found in bucket %q", path, s3Bucket)
		}
		return "", fmt.Errorf("failed to get object: %w", err)
	}
	defer func() { _ = output.Body.Close() }()

	data, err := io.ReadAll(output.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read object body: %w", err)
	}

	return string(data), nil
}

func PutBytes(ctx context.Context, path string, content []byte, contentType string) error {
	putInput := &s3.PutObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(path),
		Body:   bytes.NewReader(content),
	}
	if contentType != "" {
		putInput.ContentType = aws.String(contentType)
	}

	_, err := s3Client.PutObject(ctx, putInput)
	return err
}

func GetBytes(ctx context.Context, path string) ([]byte, error) {
	output, err := s3Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(path),
	})
	if err != nil {
		var noSuchKey *types.NoSuchKey
		if ok := errors.As(err, &noSuchKey); ok {
			return nil, fmt.Errorf("object %q not found in bucket %q", path, s3Bucket)
		}
		return nil, fmt.Errorf("failed to get object: %w", err)
	}
	defer func() { _ = output.Body.Close() }()

	return io.ReadAll(output.Body)
}

func Delete(ctx context.Context, path string) error {
	_, err := s3Client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(path),
	})
	if err != nil {
		return fmt.Errorf("deleting s3://%s/%s: %w", s3Bucket, path, err)
	}
	return nil
}

func List(ctx context.Context, prefix string, extension string) ([]string, error) {
	var result []string
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(s3Bucket),
		Prefix: aws.String(prefix),
	}

	paginator := s3.NewListObjectsV2Paginator(s3Client, input)

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing S3 objects: s3://%s/%s/*.%s %w", s3Bucket, prefix, extension, err)
		}

		for _, obj := range page.Contents {
			if strings.HasSuffix(*obj.Key, "."+extension) {
				result = append(result, *obj.Key)
			}
		}
	}

	return result, nil
}
