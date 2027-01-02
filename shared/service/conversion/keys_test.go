package conversion

import (
	"context"
	"strings"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestNormalizeOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://Shop.Example.com/": "https://shop.example.com",
		"http://localhost:5173":     "http://localhost:5173",
		" https://a.b ":             "https://a.b",
		"HTTPS://x.y:8443":          "https://x.y:8443",
	} {
		got, ok := NormalizeOrigin(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"", "shop.example.com", "ftp://a.b", "https://a.b/path", "https://a.b?q=1", "https://u:p@a.b", "*", "null", "javascript:alert(1)"} {
		_, ok := NormalizeOrigin(bad)
		assert.False(t, ok, bad)
	}
}

func TestKeysLifecycle(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)

		_, err := CreateKey(ctx, org, nil, KeyInput{Name: "shop"})
		assert.ErrorIs(t, err, service.ErrValidation, "an origin is required")
		_, err = CreateKey(ctx, org, nil, KeyInput{AllowedOrigins: []string{"shop.example.com"}})
		assert.ErrorIs(t, err, service.ErrValidation)

		k, err := CreateKey(ctx, org, nil, KeyInput{Name: " shop ", AllowedOrigins: []string{"https://Shop.example.com/", "https://shop.example.com"}})
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(k.Key, KeyPrefix))
		assert.Len(t, k.Key, len(KeyPrefix)+24)
		assert.Equal(t, "shop", k.Name)
		assert.Equal(t, []string{"https://shop.example.com"}, k.AllowedOrigins, "normalized and de-duplicated")

		ko, err := Authenticate(ctx, k.Key, "https://shop.example.com")
		require.NoError(t, err)
		assert.Equal(t, org, ko.OrgID)
		_, err = Authenticate(ctx, k.Key, "https://evil.example.com")
		assert.ErrorIs(t, err, ErrOriginNotAllowed)
		_, err = Authenticate(ctx, k.Key, "")
		assert.ErrorIs(t, err, ErrOriginNotAllowed, "no Origin header")
		_, err = Authenticate(ctx, KeyPrefix+strings.Repeat("x", 24), "https://shop.example.com")
		assert.ErrorIs(t, err, ErrUnknownKey)
		_, err = Authenticate(ctx, "lnk_notapublishablekey", "https://shop.example.com")
		assert.ErrorIs(t, err, ErrUnknownKey)
		assert.Equal(t, 1, scanInt(t, "SELECT count(*) FROM conversion_key WHERE last_used_at IS NOT NULL"))

		// the origins can change; another organization can't touch the key
		k2, err := UpdateKey(ctx, org, k.ID, KeyInput{Name: "shop", AllowedOrigins: []string{"https://evil.example.com"}})
		require.NoError(t, err)
		assert.Equal(t, k.Key, k2.Key)
		_, err = Authenticate(ctx, k.Key, "https://evil.example.com")
		require.NoError(t, err)
		_, err = UpdateKey(ctx, uuid.Must(uuid.NewV4()), k.ID, KeyInput{AllowedOrigins: []string{"https://a.b"}})
		assert.ErrorIs(t, err, service.ErrNotFound)

		// rotation: a new key with the same origins; the old one works until its grace period ends
		rotated, err := RotateKey(ctx, org, k.ID, nil)
		require.NoError(t, err)
		assert.NotEqual(t, k.Key, rotated.Key)
		assert.Equal(t, []string{"https://evil.example.com"}, rotated.AllowedOrigins)
		_, err = Authenticate(ctx, k.Key, "https://evil.example.com")
		require.NoError(t, err, "within the grace period")
		exec(t, "UPDATE conversion_key SET expires_at = now() - interval '1 second' WHERE id = $1", k.ID)
		_, err = Authenticate(ctx, k.Key, "https://evil.example.com")
		assert.ErrorIs(t, err, ErrUnknownKey, "after the grace period")
		_, err = RotateKey(ctx, org, k.ID, nil)
		assert.ErrorIs(t, err, service.ErrNotFound, "an expired key can't be rotated")

		// revocation is immediate
		require.NoError(t, RevokeKey(ctx, org, rotated.ID))
		_, err = Authenticate(ctx, rotated.Key, "https://evil.example.com")
		assert.ErrorIs(t, err, ErrUnknownKey)
		assert.ErrorIs(t, RevokeKey(ctx, org, rotated.ID), service.ErrNotFound)

		list, err := ListKeys(ctx, org)
		require.NoError(t, err)
		assert.Len(t, list, 2)
	})
}

func TestKeysLimit(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		org := newOrg(t, 1)
		in := KeyInput{AllowedOrigins: []string{"https://a.b"}}
		var last *Key
		for range MaxKeysPerOrg {
			k, err := CreateKey(ctx, org, nil, in)
			require.NoError(t, err)
			last = k
		}
		_, err := CreateKey(ctx, org, nil, in)
		assert.ErrorIs(t, err, service.ErrForbidden)
		require.NoError(t, RevokeKey(ctx, org, last.ID))
		_, err = CreateKey(ctx, org, nil, in)
		assert.NoError(t, err, "a revoked key frees a slot")
	})
}
