package audit

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// ---- file store ----------------------------------------------------------------------------------------

func TestFileStorePutOpenLocation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := NewFileStore(dir)

	require.NoError(t, s.Put(ctx, "2020/03/platform.jsonl.gz", strings.NewReader("first"), 5))
	r, err := s.Open(ctx, "2020/03/platform.jsonl.gz")
	require.NoError(t, err)
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	assert.Equal(t, "first", string(b))
	assert.Equal(t, "file://"+filepath.ToSlash(filepath.Join(dir, "2020", "03", "platform.jsonl.gz")), s.Location("2020/03/platform.jsonl.gz"))

	// rewriting replaces the file; no temp file is left behind
	require.NoError(t, s.Put(ctx, "2020/03/platform.jsonl.gz", strings.NewReader("second"), 6))
	b, err = os.ReadFile(filepath.Join(dir, "2020", "03", "platform.jsonl.gz"))
	require.NoError(t, err)
	assert.Equal(t, "second", string(b))
	entries, err := os.ReadDir(filepath.Join(dir, "2020", "03"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "platform.jsonl.gz", entries[0].Name())

	// a key can't leave the directory
	require.Error(t, s.Put(ctx, "../escape.gz", strings.NewReader("x"), 1))
	_, err = s.Open(ctx, "2020/../../escape.gz")
	require.Error(t, err)
	_, err = os.Stat(filepath.Join(filepath.Dir(dir), "escape.gz"))
	assert.True(t, os.IsNotExist(err))

	// a missing file
	_, err = s.Open(ctx, "1999/01/platform.jsonl.gz")
	assert.ErrorIs(t, err, os.ErrNotExist)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestFileStorePutFailures(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := NewFileStore(dir)

	// the body fails half-way: nothing is left under the key, nor a temp file
	err := s.Put(ctx, "2020/04/platform.jsonl.gz", io.MultiReader(strings.NewReader("partial"), failingReader{}), 100)
	require.Error(t, err)
	_, err = os.Stat(filepath.Join(dir, "2020", "04", "platform.jsonl.gz"))
	assert.True(t, os.IsNotExist(err))
	entries, err := os.ReadDir(filepath.Join(dir, "2020", "04"))
	require.NoError(t, err)
	assert.Empty(t, entries)

	// an unwritable location
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	ro := filepath.Join(dir, "ro")
	require.NoError(t, os.Mkdir(ro, 0o500))
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	require.Error(t, NewFileStore(ro).Put(ctx, "2020/04/platform.jsonl.gz", strings.NewReader("x"), 1))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "ro2", "2020"), 0o700))
	require.NoError(t, os.Chmod(filepath.Join(dir, "ro2", "2020"), 0o500))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "ro2", "2020"), 0o700) })
	require.Error(t, NewFileStore(filepath.Join(dir, "ro2")).Put(ctx, "2020/platform.jsonl.gz", strings.NewReader("x"), 1))
}

func TestParseStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := ParseStore(ctx, "  file://localhost"+dir+"/  ")
	require.NoError(t, err)
	assert.Equal(t, "file://"+dir+"/k", s.Location("k"))

	for _, bad := range []string{"file://otherhost/var/audit", "file:relative", "s3:///prefix/", "gs://bucket/", "%zz"} {
		_, err := ParseStore(ctx, bad)
		assert.Error(t, err, bad)
	}

	// an S3 location: building the client needs no network; keys go under the prefix
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "no-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "no-credentials"))
	s, err = ParseStore(ctx, "s3://audit-bucket/lnkby/audit/")
	require.NoError(t, err)
	assert.Equal(t, "s3://audit-bucket/lnkby/audit/2020/03/platform.jsonl.gz", s.Location("2020/03/platform.jsonl.gz"))
	s, err = ParseStore(ctx, "s3://audit-bucket")
	require.NoError(t, err)
	assert.Equal(t, "s3://audit-bucket/2020/03/platform.jsonl.gz", s.Location("2020/03/platform.jsonl.gz"))

	assert.Equal(t, "", cleanPrefix("/"))
	assert.Equal(t, "a/b/", cleanPrefix("/a/b"))
}

// ---- verify --------------------------------------------------------------------------------------------

func gzipLines(t *testing.T, lines ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	for _, l := range lines {
		_, err := gz.Write([]byte(l + "\n"))
		require.NoError(t, err)
	}
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestVerify(t *testing.T) {
	ctx := context.Background()
	s := newMemStore()
	put := func(key string, b []byte) { require.NoError(t, s.Put(ctx, key, bytes.NewReader(b), int64(len(b)))) }
	entry := `{"id":"` + newID().String() + `","action":"link.created"}`
	good := gzipLines(t, entry, entry)
	put("good", good)
	require.NoError(t, Verify(ctx, s, "good", 2, sumOf(good)))

	cases := map[string]struct {
		key     string
		entries int64
		sum     string
		want    string
	}{
		"missing":      {"absent", 2, sumOf(good), "can't read"},
		"wrong count":  {"good", 3, sumOf(good), "holds 2 entries, 3 were written"},
		"wrong sum":    {"good", 2, sumOf([]byte("other")), "SHA-256"},
		"not gzip":     {"plain", 1, "", "not gzip"},
		"not an entry": {"junk", 1, "", "line 1 is not an audit entry"},
		"no action":    {"noaction", 1, "", "line 1 is not an audit entry"},
		"truncated":    {"truncated", 2, "", "unexpected EOF"},
	}
	put("plain", []byte(entry+"\n"))
	put("junk", gzipLines(t, "not json"))
	put("noaction", gzipLines(t, `{"id":"`+newID().String()+`"}`))
	put("truncated", good[:len(good)-12])
	for name, c := range cases {
		err := Verify(ctx, s, c.key, c.entries, c.sum)
		require.Error(t, err, name)
		assert.ErrorIs(t, err, ErrVerify, name)
		assert.Contains(t, err.Error(), c.want, name)
	}

	// junk after the gzip stream (gzip reads it as the start of another member): not a valid archive
	trailing := append(append([]byte{}, good...), []byte("tail")...)
	put("trailing", trailing)
	assert.ErrorIs(t, Verify(ctx, s, "trailing", 2, sumOf(trailing)), ErrVerify)
}

// ---- archive error paths -------------------------------------------------------------------------------

// readBackFails stores files but can't read them back.
type readBackFails struct{ *memStore }

func (readBackFails) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("read back failed")
}

func TestArchiveReadBackFailureKeepsPartition(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		rep, err := ArchiveExpired(context.Background(), readBackFails{newMemStore()}, 13, time.Now())
		require.Error(t, err)
		assert.Equal(t, []string{"2020-03"}, rep.Failed)
		assert.Empty(t, rep.Archived)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 6, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"), "nothing dropped")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_archive"))
		dropOldMonth(t)
	})
}

// A file store that can't be written (e.g. a full or read-only disk) keeps the month.
func TestArchiveFileStoreWriteFailureKeepsPartition(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		ro := filepath.Join(t.TempDir(), "ro")
		require.NoError(t, os.Mkdir(ro, 0o500))
		t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
		_, err := ArchiveExpired(context.Background(), NewFileStore(ro), 13, time.Now())
		require.Error(t, err)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 6, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_archive"))
		dropOldMonth(t)
	})
}

func TestArchiveMonthRejectsOtherTables(t *testing.T) {
	_, err := ArchiveMonth(context.Background(), newMemStore(), Partition{Name: "customer", Month: time.Now()})
	require.ErrorContains(t, err, "not an audit partition")
}

// A retention below one month is treated as one month: the current and the previous month are kept.
func TestArchiveRetentionAtLeastOneMonth(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		Log(userCtx(newID(), "u@x.io"), Entry{Action: "link.created"})
		rep, err := ArchiveExpired(context.Background(), newMemStore(), 0, time.Now())
		require.NoError(t, err)
		assert.Contains(t, rep.Archived, "2020-03")
		assert.NotContains(t, rep.Archived, time.Now().UTC().Format("2006-01"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))
	})
}

// ---- job -----------------------------------------------------------------------------------------------

// A failing archive doesn't stop the other steps, and the run reports the failure.
func TestJobArchiveFailureStillRunsOtherSteps(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		gone := newID()
		ctx := userCtx(newID(), "u@x.io")
		Log(ctx, Entry{Action: "link.created", OrgID: &gone})
		Log(ctx, Entry{Action: "org.deleted", ObjectType: "organization", ObjectID: gone.String()})
		down := newMemStore()
		down.failPut = true
		at := time.Now().Add(100 * 24 * time.Hour) // past the 90-day grace
		rep, err := RunJob(context.Background(), Config{RetentionMonths: 13, DeletedOrgDays: 90, DeletedUserDays: 90, Store: down, AheadMonths: 1}, at)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "audit job:")
		assert.Contains(t, err.Error(), "could not be archived")
		assert.Equal(t, []string{"2020-03"}, rep.Archive.Failed)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 1, rep.PurgedOrgs, "the purge still ran")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE org_id = $1", gone))
		dropOldMonth(t)
	})
}

func TestConfigFromEnv(t *testing.T) {
	ctx := context.Background()
	for _, k := range []string{"AUDIT_RETENTION_MONTHS", "AUDIT_DELETED_ORG_DAYS", "AUDIT_DELETED_USER_DAYS", "AUDIT_ARCHIVE"} {
		t.Setenv(k, "")
	}
	c, err := ConfigFromEnv(ctx)
	require.NoError(t, err)
	assert.Equal(t, Config{RetentionMonths: 13, DeletedOrgDays: 90, DeletedUserDays: 90, AheadMonths: 2}, c)

	dir := t.TempDir()
	t.Setenv("AUDIT_RETENTION_MONTHS", " 24 ")
	t.Setenv("AUDIT_DELETED_ORG_DAYS", "30")
	t.Setenv("AUDIT_DELETED_USER_DAYS", "7")
	t.Setenv("AUDIT_ARCHIVE", "file://"+dir)
	c, err = ConfigFromEnv(ctx)
	require.NoError(t, err)
	assert.Equal(t, 24, c.RetentionMonths)
	assert.Equal(t, 30, c.DeletedOrgDays)
	assert.Equal(t, 7, c.DeletedUserDays)
	require.NotNil(t, c.Store)
	assert.Equal(t, "file://"+dir+"/k", c.Store.Location("k"))

	for _, v := range []string{"0", "-3", "twelve"} {
		t.Setenv("AUDIT_DELETED_USER_DAYS", v)
		_, err = ConfigFromEnv(ctx)
		require.ErrorContains(t, err, "AUDIT_DELETED_USER_DAYS must be a positive number", v)
	}
	t.Setenv("AUDIT_DELETED_USER_DAYS", "")
	t.Setenv("AUDIT_ARCHIVE", "ftp://nope/")
	_, err = ConfigFromEnv(ctx)
	require.Error(t, err)
}

// countingStore counts archive attempts (one Put per run with a month to archive) and always fails, so the
// month stays and every run tries again.
type countingStore struct {
	*memStore
	puts atomic.Int32
}

func (s *countingStore) Put(context.Context, string, io.Reader, int64) error {
	s.puts.Add(1)
	return errors.New("store is down")
}

func TestRunLoopRunsEveryIntervalUntilCancelled(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		store := &countingStore{memStore: newMemStore()}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLoop(ctx, Config{RetentionMonths: 13, DeletedOrgDays: 90, DeletedUserDays: 90, Store: store, AheadMonths: 1}, 30*time.Millisecond)
		}()
		require.Eventually(t, func() bool { return store.puts.Load() >= 3 }, 10*time.Second, 10*time.Millisecond,
			"runs now and then on every tick")
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RunLoop did not stop when its context ended")
		}
		n := store.puts.Load()
		time.Sleep(100 * time.Millisecond)
		assert.Equal(t, n, store.puts.Load(), "no runs after it stopped")
		assert.True(t, partitionExists(t, "audit_log_y2020m03"), "failed runs never drop the month")
		dropOldMonth(t)
	})
}

// The first run happens immediately, not after the first interval; and a nil store is allowed (it warns).
func TestRunLoopRunsImmediately(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		store := &countingStore{memStore: newMemStore()}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			RunLoop(ctx, Config{RetentionMonths: 13, Store: store, AheadMonths: 1}, time.Hour)
		}()
		require.Eventually(t, func() bool { return store.puts.Load() == 1 }, 10*time.Second, 10*time.Millisecond)
		cancel()
		<-done

		ctx, cancel = context.WithCancel(context.Background())
		cancel()
		RunLoop(ctx, Config{RetentionMonths: 13, AheadMonths: 1}, time.Hour) // returns after its one run
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		dropOldMonth(t)
	})
}
