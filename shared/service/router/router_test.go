package router

import (
	"context"
	"os"
	"testing"

	sdb "github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

// seedShortURLs inserts bare active short URLs so router branch targets satisfy the FK.
func seedShortURLs(t *testing.T, ctx context.Context, keys ...string) {
	t.Helper()
	conn, err := sdb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	for _, k := range keys {
		_, err := conn.Exec(ctx, "INSERT INTO shorturl (key, target, status) VALUES ($1, $2, 'active')", k, "https://"+k+".example")
		require.NoError(t, err)
	}
}

func TestRouterCRUD(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "shorturl", "router", "router_branch"}, func() {
		ctx := context.Background()
		seedShortURLs(t, ctx, "k1", "k2", "k3")
		k1, k2, k3 := "k1", "k2", "k3"

		r, err := CreateRouter(ctx, &Router{
			Name:             "App splitter",
			Mode:             "pick",
			DefaultTargetKey: &k3,
			Branches: []Branch{
				{Label: "iPhone", TargetKey: &k1},
				{Label: "Android", TargetKey: &k2},
			},
		}, nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "pick", r.Mode)
		assert.Equal(t, "k3", *r.DefaultTargetKey)
		require.Len(t, r.Branches, 2)
		assert.Equal(t, "iPhone", r.Branches[0].Label)
		assert.Equal(t, "k1", *r.Branches[0].TargetKey)
		assert.Equal(t, 0, r.Branches[0].Position)
		assert.Equal(t, 1, r.Branches[1].Position) // order preserved

		got, err := GetRouter(ctx, r.ID.String(), nil)
		require.NoError(t, err)
		assert.Equal(t, r.ID, got.ID)
		require.Len(t, got.Branches, 2)

		list, err := ListRouters(ctx, nil)
		require.NoError(t, err)
		assert.Len(t, list, 1)

		// update replaces the branch set
		upd, err := UpdateRouter(ctx, r.ID.String(), &Router{
			Name:     "Renamed",
			Mode:     "pick",
			Branches: []Branch{{Label: "Only", TargetKey: &k2}},
		}, nil)
		require.NoError(t, err)
		assert.Equal(t, "Renamed", upd.Name)
		require.Len(t, upd.Branches, 1)
		assert.Equal(t, "k2", *upd.Branches[0].TargetKey)

		require.NoError(t, DeleteRouter(ctx, r.ID.String(), nil))
		_, err = GetRouter(ctx, r.ID.String(), nil)
		require.Error(t, err)
	})
}

func TestRouterBranchTargetDetachOnDelete(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "shorturl", "router", "router_branch"}, func() {
		ctx := context.Background()
		seedShortURLs(t, ctx, "d1")
		d1 := "d1"

		r, err := CreateRouter(ctx, &Router{Name: "R", Mode: "pick", Branches: []Branch{{Label: "x", TargetKey: &d1}}}, nil, nil)
		require.NoError(t, err)

		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "DELETE FROM shorturl WHERE key = 'd1'")
		require.NoError(t, err)
		conn.Release()

		// deleting the target link nulls the branch target (ON DELETE SET NULL), not the branch
		got, err := GetRouter(ctx, r.ID.String(), nil)
		require.NoError(t, err)
		require.Len(t, got.Branches, 1)
		assert.Nil(t, got.Branches[0].TargetKey)
	})
}
