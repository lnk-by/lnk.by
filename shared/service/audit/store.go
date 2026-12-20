package audit

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnk.by/aws/s3client"
)

// Store is where archive files go: a directory or an S3 bucket/prefix (AUDIT_ARCHIVE). Keys are
// slash-separated ("2025/11/platform.jsonl.gz"), relative to the configured prefix.
type Store interface {
	Put(ctx context.Context, key string, body io.Reader, size int64) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	// Location is the file's full address, recorded in audit_archive (s3://bucket/prefix/key, file:///dir/key).
	Location(key string) string
}

// ParseStore builds the store from an AUDIT_ARCHIVE value: s3://bucket/prefix/ or file:///absolute/dir/.
// Empty means archiving is off (nil store, no error).
func ParseStore(ctx context.Context, raw string) (Store, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("AUDIT_ARCHIVE %q: %w", raw, err)
	}
	switch u.Scheme {
	case "file":
		if (u.Host != "" && u.Host != "localhost") || u.Path == "" || !filepath.IsAbs(u.Path) {
			return nil, fmt.Errorf("AUDIT_ARCHIVE %q: a file:// location needs an absolute path (file:///var/lib/lnkby/audit/)", raw)
		}
		return NewFileStore(u.Path), nil
	case "s3":
		if u.Host == "" {
			return nil, fmt.Errorf("AUDIT_ARCHIVE %q: no bucket (s3://bucket/prefix/)", raw)
		}
		b, err := s3client.NewBucket(ctx, u.Host)
		if err != nil {
			return nil, err
		}
		return &s3Store{bucket: b, prefix: cleanPrefix(u.Path)}, nil
	}
	return nil, fmt.Errorf("AUDIT_ARCHIVE %q: use s3://bucket/prefix/ or file:///dir/", raw)
}

func cleanPrefix(p string) string {
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	return p + "/"
}

// FileStore keeps archive files under a directory.
type FileStore struct{ dir string }

// NewFileStore returns a Store rooted at dir.
func NewFileStore(dir string) *FileStore { return &FileStore{dir: dir} }

func (f *FileStore) path(key string) (string, error) {
	clean := filepath.Clean("/" + filepath.FromSlash(key))
	if strings.Contains(key, "..") {
		return "", fmt.Errorf("invalid archive key %q", key)
	}
	return filepath.Join(f.dir, clean), nil
}

// Put writes the file atomically (temp file + rename), so a half-written file never sits under the key.
func (f *FileStore) Put(_ context.Context, key string, body io.Reader, _ int64) error {
	p, err := f.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// Open reads a file.
func (f *FileStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := f.path(key)
	if err != nil {
		return nil, err
	}
	return os.Open(p) //nolint:gosec // the key is built by the archive job, not taken from a request
}

// Location is file:///dir/key.
func (f *FileStore) Location(key string) string {
	return "file://" + filepath.ToSlash(filepath.Join(f.dir, filepath.FromSlash(key)))
}

type s3Store struct {
	bucket *s3client.Bucket
	prefix string
}

func (s *s3Store) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	return s.bucket.Put(ctx, s.prefix+key, body, size, "application/gzip")
}

func (s *s3Store) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.bucket.Open(ctx, s.prefix+key)
}

func (s *s3Store) Location(key string) string {
	return "s3://" + s.bucket.Name() + "/" + s.prefix + key
}
