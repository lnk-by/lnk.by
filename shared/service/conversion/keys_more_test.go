package conversion

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestKeyInputBounds(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		origins := func(n int) []string {
			out := make([]string, n)
			for i := range out {
				out[i] = fmt.Sprintf("https://s%d.example", i)
			}
			return out
		}

		_, err := CreateKey(ctx, org, nil, KeyInput{Name: strings.Repeat("n", maxKeyNameLen+1), AllowedOrigins: origins(1)})
		assert.ErrorIs(t, err, service.ErrValidation, "name too long")
		_, err = CreateKey(ctx, org, nil, KeyInput{AllowedOrigins: origins(MaxOrigins + 1)})
		assert.ErrorIs(t, err, service.ErrValidation, "too many origins")
		k, err := CreateKey(ctx, org, nil, KeyInput{Name: strings.Repeat("n", maxKeyNameLen), AllowedOrigins: origins(MaxOrigins)})
		require.NoError(t, err, "exactly at the bounds")
		assert.Len(t, k.AllowedOrigins, MaxOrigins)

		// an update is validated the same way and leaves the key as it was
		_, err = UpdateKey(ctx, org, k.ID, KeyInput{AllowedOrigins: []string{"https://a.b/path"}})
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = UpdateKey(ctx, org, k.ID, KeyInput{})
		assert.ErrorIs(t, err, service.ErrValidation)
		list, err := ListKeys(ctx, org)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Len(t, list[0].AllowedOrigins, MaxOrigins)

		// a revoked key can be neither edited nor rotated
		require.NoError(t, RevokeKey(ctx, org, k.ID))
		_, err = UpdateKey(ctx, org, k.ID, KeyInput{AllowedOrigins: origins(1)})
		assert.ErrorIs(t, err, service.ErrNotFound)
		_, err = RotateKey(ctx, org, k.ID, nil)
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}

// Expired keys (a rotation's old key after its grace period) don't take a slot.
func TestKeysLimitIgnoresExpired(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		in := KeyInput{AllowedOrigins: []string{"https://a.b"}}
		var first *Key
		for i := range MaxKeysPerOrg {
			k, err := CreateKey(ctx, org, nil, in)
			require.NoError(t, err)
			if i == 0 {
				first = k
			}
		}
		_, err := CreateKey(ctx, org, nil, in)
		require.ErrorIs(t, err, service.ErrForbidden)
		exec(t, "UPDATE conversion_key SET expires_at = now() - interval '1 second' WHERE id = $1", first.ID)
		_, err = CreateKey(ctx, org, nil, in)
		assert.NoError(t, err)
	})
}

// A key's last use is written at most once a minute, so a busy page doesn't turn every conversion into an
// extra UPDATE.
func TestKeyLastUsedIsCoarse(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		k, err := CreateKey(ctx, org, nil, KeyInput{AllowedOrigins: []string{"https://a.b"}})
		require.NoError(t, err)
		lastUsed := func() time.Time {
			t.Helper()
			list, err := ListKeys(ctx, org)
			require.NoError(t, err)
			require.NotNil(t, list[0].LastUsedAt)
			return *list[0].LastUsedAt
		}

		recent := time.Now().Add(-10 * time.Second).UTC().Truncate(time.Second)
		exec(t, "UPDATE conversion_key SET last_used_at = $2 WHERE id = $1", k.ID, recent)
		_, err = Authenticate(ctx, k.Key, "https://a.b")
		require.NoError(t, err)
		assert.True(t, lastUsed().Equal(recent), "used within the minute: not written again")

		stale := time.Now().Add(-2 * lastUsedCoarse).UTC().Truncate(time.Second)
		exec(t, "UPDATE conversion_key SET last_used_at = $2 WHERE id = $1", k.ID, stale)
		_, err = Authenticate(ctx, k.Key, "https://a.b")
		require.NoError(t, err)
		assert.True(t, lastUsed().After(stale), "older than a minute: written")

		// a refused origin doesn't count as a use
		exec(t, "UPDATE conversion_key SET last_used_at = $2 WHERE id = $1", k.ID, stale)
		_, err = Authenticate(ctx, k.Key, "https://evil.example")
		assert.ErrorIs(t, err, ErrOriginNotAllowed)
		assert.True(t, lastUsed().Equal(stale))
	})
}

// A rotated key in its grace period doesn't take a slot: a key can be rotated at the limit, the old key keeps
// working, and the org still can't go above MaxKeysPerOrg active keys.
func TestRotateAtKeyLimit(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		in := KeyInput{AllowedOrigins: []string{"https://a.b"}}
		var first *Key
		for i := range MaxKeysPerOrg {
			k, err := CreateKey(ctx, org, nil, in)
			require.NoError(t, err)
			if i == 0 {
				first = k
			}
		}
		rotated, err := RotateKey(ctx, org, first.ID, nil)
		require.NoError(t, err, "rotation at the limit")
		_, err = Authenticate(ctx, first.Key, "https://a.b")
		assert.NoError(t, err, "the old key works through its grace period")
		_, err = Authenticate(ctx, rotated.Key, "https://a.b")
		assert.NoError(t, err)
		_, err = CreateKey(ctx, org, nil, in)
		assert.ErrorIs(t, err, service.ErrForbidden, "still at most MaxKeysPerOrg active keys")
	})
}

// A key in its grace period already has a replacement and can't be rotated again.
func TestRotateGraceKeyRefused(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		k, err := CreateKey(ctx, org, nil, KeyInput{AllowedOrigins: []string{"https://a.b"}})
		require.NoError(t, err)
		_, err = RotateKey(ctx, org, k.ID, nil)
		require.NoError(t, err)
		_, err = RotateKey(ctx, org, k.ID, nil)
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}

// Repeated rotation can't pile up keys in their grace period beyond maxGraceKeys.
func TestRotateGraceKeysCapped(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		k, err := CreateKey(ctx, org, nil, KeyInput{AllowedOrigins: []string{"https://a.b"}})
		require.NoError(t, err)
		for range maxGraceKeys {
			k, err = RotateKey(ctx, org, k.ID, nil)
			require.NoError(t, err)
		}
		_, err = RotateKey(ctx, org, k.ID, nil)
		assert.ErrorIs(t, err, service.ErrForbidden)
		exec(t, "UPDATE conversion_key SET expires_at = now() - interval '1 second' WHERE org_id = $1 AND expires_at IS NOT NULL", org)
		_, err = RotateKey(ctx, org, k.ID, nil)
		assert.NoError(t, err, "expired keys free the grace slots")
	})
}
