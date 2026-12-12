package protection

import (
	"context"
	"os"
	"testing"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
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

// seed inserts an org + customer to satisfy the FKs, returning their ids.
func seed(t *testing.T, ctx context.Context) (orgID, custID uuid.UUID) {
	t.Helper()
	orgID, custID = service.UUID(), service.UUID()
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(ctx, "INSERT INTO customer (id, email, name, status) VALUES ($1, $2, 'T', 'active')", custID, custID.String()+"@t.test")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "INSERT INTO organization (id, name, status) VALUES ($1, 'T', 'active')", orgID)
	require.NoError(t, err)
	return orgID, custID
}

func TestDomainProtectionWorkflow(t *testing.T) {
	ctx := context.Background()
	org, cust := seed(t, ctx)

	e, err := Request(ctx, org, cust, KindDomain, "https://bankhapoalim.co.il/login")
	require.NoError(t, err)
	assert.Equal(t, "bankhapoalim.co.il", e.Value) // normalized to the registrable domain
	assert.Equal(t, StatusPending, e.Status)

	require.NoError(t, Approve(ctx, e.ID, cust))

	found := false
	for _, b := range ApprovedBrands(ctx) {
		if b.Name == "bankhapoalim.co.il" {
			found = true
		}
	}
	assert.True(t, found, "approved domain should appear as a protected brand")
}

func TestShortcodeProtectionWorkflow(t *testing.T) {
	ctx := context.Background()
	org, cust := seed(t, ctx)

	e, err := Request(ctx, org, cust, KindShortcode, "CNN")
	require.NoError(t, err)
	assert.Equal(t, "cnn", e.Value)

	_, protected, err := LookupShortcode(ctx, "cnn")
	require.NoError(t, err)
	assert.False(t, protected, "pending protection is not enforced")

	require.NoError(t, Approve(ctx, e.ID, cust))
	owner, protected, err := LookupShortcode(ctx, "cnn")
	require.NoError(t, err)
	assert.True(t, protected)
	assert.Equal(t, org, owner)
}

func TestReject(t *testing.T) {
	ctx := context.Background()
	org, cust := seed(t, ctx)
	e, err := Request(ctx, org, cust, KindShortcode, "rejectme")
	require.NoError(t, err)
	require.NoError(t, Reject(ctx, e.ID, cust, "not your brand"))
	_, protected, _ := LookupShortcode(ctx, "rejectme")
	assert.False(t, protected)
}

func TestDuplicateApprovalConflicts(t *testing.T) {
	ctx := context.Background()
	o1, c1 := seed(t, ctx)
	o2, c2 := seed(t, ctx)
	e1, err := Request(ctx, o1, c1, KindShortcode, "acme")
	require.NoError(t, err)
	e2, err := Request(ctx, o2, c2, KindShortcode, "acme")
	require.NoError(t, err)

	require.NoError(t, Approve(ctx, e1.ID, c1))
	assert.ErrorIs(t, Approve(ctx, e2.ID, c2), service.ErrConflict)
}
