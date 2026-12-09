package sealedcontext

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := testdb.Start(context.Background())
			defer stop()
			return m.Run()
		}(),
	)
}

// consume runs ConsumeTx in its own committed transaction (as a caller would).
func consume(t *testing.T, token, email string) (*SealedContext, error) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	tx, err := conn.Begin(context.Background())
	require.NoError(t, err)
	defer tx.Rollback(context.Background()) //nolint:errcheck
	sc, err := ConsumeTx(context.Background(), tx, token, email)
	if err == nil {
		require.NoError(t, tx.Commit(context.Background()))
	}
	return sc, err
}

func TestMintGetConsumeSingleUse(t *testing.T) {
	testdb.WithTable(t, "sealed_context", func() {
		email := "a@example.com"
		token, err := Mint(context.Background(), KindOrgInvite, map[string]any{"k": "v"}, &email, nil, nil, time.Hour, 1)
		require.NoError(t, err)

		got, err := Get(context.Background(), token)
		require.NoError(t, err)
		assert.Equal(t, KindOrgInvite, got.Kind)
		assert.False(t, got.Expired())

		sc, err := consume(t, token, email)
		require.NoError(t, err)
		assert.Equal(t, "v", sc.Payload["k"])

		// single-use: a second consume fails
		_, err = consume(t, token, email)
		assert.ErrorIs(t, err, ErrExpired)
	})
}

func TestEmailBinding(t *testing.T) {
	testdb.WithTable(t, "sealed_context", func() {
		email := "owner@example.com"
		token, err := Mint(context.Background(), KindOrgInvite, map[string]any{}, &email, nil, nil, time.Hour, 1)
		require.NoError(t, err)

		// wrong email does not consume
		_, err = consume(t, token, "intruder@example.com")
		assert.ErrorIs(t, err, ErrEmailMismatch)

		// the bound email (case-insensitive) succeeds
		_, err = consume(t, token, "OWNER@example.com")
		assert.NoError(t, err)
	})
}

func TestExpired(t *testing.T) {
	testdb.WithTable(t, "sealed_context", func() {
		token, err := Mint(context.Background(), KindOrgInvite, map[string]any{}, nil, nil, nil, -time.Minute, 1)
		require.NoError(t, err)

		got, err := Get(context.Background(), token)
		require.NoError(t, err)
		assert.True(t, got.Expired())

		_, err = consume(t, token, "")
		assert.ErrorIs(t, err, ErrExpired)
	})
}

func TestNotFound(t *testing.T) {
	testdb.WithTable(t, "sealed_context", func() {
		_, err := Get(context.Background(), "does-not-exist")
		assert.ErrorIs(t, err, ErrNotFound)
	})
}
