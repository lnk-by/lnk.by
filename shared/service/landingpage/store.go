package landingpage

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnk.by/aws/s3client"
)

// Store is the object storage backing landing-page configuration, templates and uploaded
// images. It is the single seam between this package and the backend (S3 or filesystem),
// so the rest of the package has no direct dependency on either and can be tested with a
// fake.
type Store interface {
	GetString(ctx context.Context, path string) (string, error)
	PutString(ctx context.Context, path string, content string) error
	GetBytes(ctx context.Context, path string) ([]byte, error)
	PutBytes(ctx context.Context, path string, content []byte, contentType string) error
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

func (s3Store) GetBytes(ctx context.Context, path string) ([]byte, error) {
	return s3client.GetBytes(ctx, path)
}

func (s3Store) PutBytes(ctx context.Context, path string, content []byte, contentType string) error {
	return s3client.PutBytes(ctx, path, content, contentType)
}

func (s3Store) Delete(ctx context.Context, path string) error {
	return s3client.Delete(ctx, path)
}

func (s3Store) List(ctx context.Context, prefix string, extension string) ([]string, error) {
	return s3client.List(ctx, prefix, extension)
}

// fileStore is a filesystem-backed Store used by the standalone server (and tests). Every
// slash-separated key is resolved under base, so keys stay identical to the S3 ones.
type fileStore struct{ base string }

// NewFileStore returns a filesystem-backed Store rooted at baseDir.
func NewFileStore(baseDir string) Store { return fileStore{base: baseDir} }

func (f fileStore) resolve(key string) string {
	return filepath.Join(f.base, filepath.FromSlash(key))
}

func (f fileStore) GetString(ctx context.Context, path string) (string, error) {
	b, err := f.GetBytes(ctx, path)
	return string(b), err
}

func (f fileStore) PutString(ctx context.Context, path string, content string) error {
	return f.PutBytes(ctx, path, []byte(content), "")
}

func (f fileStore) GetBytes(_ context.Context, path string) ([]byte, error) {
	b, err := os.ReadFile(f.resolve(path))
	if err != nil {
		return nil, fmt.Errorf("reading %q: %w", path, err)
	}
	return b, nil
}

func (f fileStore) PutBytes(_ context.Context, path string, content []byte, _ string) error {
	full := f.resolve(path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("creating directory for %q: %w", path, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		return fmt.Errorf("writing %q: %w", path, err)
	}
	return nil
}

func (f fileStore) Delete(_ context.Context, path string) error {
	if err := os.Remove(f.resolve(path)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("deleting %q: %w", path, err)
	}
	return nil
}

// List returns the keys under prefix that end in "."+extension. Like S3, prefix need not end at a
// directory: "pages/abc." lists "pages/abc.html" and "pages/abc.he.html".
func (f fileStore) List(_ context.Context, prefix string, extension string) ([]string, error) {
	var keys []string
	root := f.resolve(prefix)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		root = filepath.Dir(root)
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && os.IsNotExist(err):
			return nil // an absent prefix directory just means "no objects"
		case err != nil:
			return err
		case d.IsDir() || !strings.HasSuffix(p, "."+extension):
			return nil
		}
		rel, err := filepath.Rel(f.base, p)
		if err != nil {
			return err
		}
		if key := filepath.ToSlash(rel); strings.HasPrefix(key, strings.TrimPrefix(prefix, "/")) {
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing %q: %w", prefix, err)
	}
	return keys, nil
}

// InitStoreFromEnv selects the backing store from the environment: PAGE_STORE=s3 uses S3
// (initializing the client from AWS_REGION/S3_BUCKET), anything else uses a filesystem
// store rooted at PAGE_STORE_DIR (default "."). The AWS lambdas keep the S3 default and do
// not call this.
func InitStoreFromEnv(ctx context.Context) {
	if strings.EqualFold(os.Getenv("PAGE_STORE"), "s3") {
		s3client.InitializeFromEnvironment(ctx)
		SetStore(s3Store{})
		return
	}
	dir := os.Getenv("PAGE_STORE_DIR")
	if dir == "" {
		dir = "."
	}
	SetStore(NewFileStore(dir))
}
