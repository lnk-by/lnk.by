package s3client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// auditFakeS3 is a minimal in-memory S3 (path-style PUT/GET object) so Bucket can be exercised without AWS.
type auditFakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte // "/bucket/key" → body
	types   map[string]string
}

func (f *auditFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.objects[r.URL.Path] = b
		f.types[r.URL.Path] = r.Header.Get("Content-Type")
		w.Header().Set("ETag", `"etag"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		b, ok := f.objects[r.URL.Path]
		if !ok {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
			return
		}
		_, _ = w.Write(b)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// auditFakeBucket points the SDK's default config at the fake (an IP endpoint makes it use path-style URLs)
// with static credentials, isolated from the developer's ~/.aws.
func auditFakeBucket(t *testing.T, name string) (*Bucket, *auditFakeS3) {
	t.Helper()
	fake := &auditFakeS3{objects: map[string][]byte{}, types: map[string]string{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ENDPOINT_URL", "")
	t.Setenv("AWS_ENDPOINT_URL_S3", srv.URL)
	b, err := NewBucket(context.Background(), name)
	if err != nil {
		t.Fatalf("NewBucket: %v", err)
	}
	return b, fake
}

func TestAuditBucketPutOpen(t *testing.T) {
	ctx := context.Background()
	b, fake := auditFakeBucket(t, "audit-archive")
	if b.Name() != "audit-archive" {
		t.Fatalf("Name() = %q", b.Name())
	}

	body := "gzip bytes, streamed"
	if err := b.Put(ctx, "lnkby/2020/03/platform.jsonl.gz", strings.NewReader(body), int64(len(body)), "application/gzip"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	const path = "/audit-archive/lnkby/2020/03/platform.jsonl.gz"
	if got := string(fake.objects[path]); got != body {
		t.Fatalf("stored %q at %s, want %q (objects: %v)", got, path, body, fake.objects)
	}
	if got := fake.types[path]; got != "application/gzip" {
		t.Errorf("content type %q", got)
	}

	r, err := b.Open(ctx, "lnkby/2020/03/platform.jsonl.gz")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(got) != body {
		t.Fatalf("Open read %q, %v", got, err)
	}

	// no content type: the SDK's default, not an empty header
	if err := b.Put(ctx, "plain", strings.NewReader("x"), 1, ""); err != nil {
		t.Fatalf("Put without a content type: %v", err)
	}

	// a missing object: the error names the location
	_, err = b.Open(ctx, "lnkby/1999/01/platform.jsonl.gz")
	if err == nil || !strings.Contains(err.Error(), "reading s3://audit-archive/lnkby/1999/01/platform.jsonl.gz") {
		t.Fatalf("Open of a missing key: %v", err)
	}
}

func TestAuditBucketPutFailure(t *testing.T) {
	b, _ := auditFakeBucket(t, "audit-archive")
	// a body shorter than the declared size can't be uploaded; the error names the location
	err := b.Put(context.Background(), "k", strings.NewReader("short"), 100, "application/gzip")
	if err == nil || !strings.Contains(err.Error(), "uploading s3://audit-archive/k") {
		t.Fatalf("Put with a short body: %v", err)
	}
}
