package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// One invocation creates the partitions ahead; a bad configuration fails the invocation.
func TestJob(t *testing.T) {
	t.Setenv("AUDIT_ARCHIVE", "")
	rep, err := job(context.Background())
	require.NoError(t, err)
	assert.Empty(t, rep.Archived, "without AUDIT_ARCHIVE nothing is dropped")

	now := time.Now().UTC() // from the 1st: AddDate on Dec 29-31 skips February
	ahead := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC)
	part := fmt.Sprintf("audit_log_y%04dm%02d", ahead.Year(), ahead.Month())
	assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", part), "two months ahead")

	t.Run("bad archive", func(t *testing.T) {
		t.Setenv("AUDIT_ARCHIVE", "ftp://nowhere/")
		_, err := job(context.Background())
		assert.Error(t, err)
	})
	t.Run("bad retention", func(t *testing.T) {
		t.Setenv("AUDIT_RETENTION_MONTHS", "0")
		_, err := job(context.Background())
		assert.Error(t, err)
	})
}
