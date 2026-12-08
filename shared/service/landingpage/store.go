package landingpage

import (
	"context"

	"github.com/lnk.by/aws/s3client"
)

// Store is the object storage backing landing-page configuration and templates.
// It is the single seam between this package and S3, so the rest of the package
// has no direct dependency on s3client and can be tested with a fake.
type Store interface {
	GetString(ctx context.Context, path string) (string, error)
	PutString(ctx context.Context, path string, content string) error
	Delete(ctx context.Context, path string) error
	List(ctx context.Context, prefix string, extension string) ([]string, error)
}

// store is the active backend; defaults to S3, overridable via SetStore (tests).
var store Store = s3Store{}

// SetStore replaces the backing store and returns the previous one, so a test
// can restore it: defer landingpage.SetStore(landingpage.SetStore(fake)).
func SetStore(s Store) Store {
	prev := store
	store = s
	return prev
}

// s3Store is the production backend, delegating to the s3client package.
type s3Store struct{}

func (s3Store) GetString(ctx context.Context, path string) (string, error) {
	return s3client.GetString(ctx, path)
}

func (s3Store) PutString(ctx context.Context, path string, content string) error {
	return s3client.PutString(ctx, path, content)
}

func (s3Store) Delete(ctx context.Context, path string) error {
	return s3client.Delete(ctx, path)
}

func (s3Store) List(ctx context.Context, prefix string, extension string) ([]string, error) {
	return s3client.List(ctx, prefix, extension)
}
