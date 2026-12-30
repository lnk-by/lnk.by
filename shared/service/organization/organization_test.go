package organization

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	realdb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/membership"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/test/service"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := db.Start(context.Background())
			defer stop()

			return m.Run() // Run tests
		}(),
	)
}

func TestListEmpty(t *testing.T) {
	db.WithTable(t, "organization", func() {
		organizations := service.List(t, ListSQL, nil, 0, 10)
		assert.Equal(t, 0, len(organizations))
	})
}

func TestCRUDL(t *testing.T) {
	name := "HornsAndHooves"
	name2 := "HoovesAndHorns"

	db.WithTables(t, []string{"customer", "organization", "membership"}, func() {
		org := Organization{Name: name}
		created := service.Create(t, CreateSQL, &org)
		assert.Equal(t, name, created.Name)
		assert.Equal(t, utils.StatusActive, created.Status)

		// The DB-managed timestamps come back from the create itself, not only from a later read.
		assert.WithinDuration(t, time.Now(), created.CreatedAt, time.Minute)
		assert.Equal(t, created.CreatedAt, created.UpdatedAt)
		retrieved := service.Retrieve(t, RetrieveSQL, created.ID.String())
		assert.Equal(t, created, retrieved)

		id := retrieved.ID
		retrieved.ID = uuid.Nil
		retrieved.Name = name2

		updated := service.Update(t, UpdateSQL, id.String(), retrieved)
		assert.Equal(t, id, updated.ID)
		assert.Equal(t, created.CreatedAt, updated.CreatedAt)
		assert.False(t, updated.UpdatedAt.Before(created.UpdatedAt))
		assert.Equal(t, name2, updated.Name)
		assert.Equal(t, utils.StatusActive, updated.Status)

		// An organization is listed via the caller's membership in it, so add a member.
		member := service.Create(t, customer.CreateSQL, &customer.Customer{Email: "member@example.com", Name: "Member"})
		addMembership(t, member.ID, id, membership.RoleMember)

		listed := service.List(t, ListSQL, &member.ID, 0, 10)
		assert.Len(t, listed, 1)
		assert.Equal(t, updated, listed[0])

		// deleting the member cascades its membership, so the org is no longer listed
		service.Delete(t, customer.DeleteSQL, member.ID.String())
		listed = service.List(t, ListSQL, &member.ID, 0, 10)
		assert.Len(t, listed, 0)
	})
}

func TestPlanOfAndSetPlan(t *testing.T) {
	db.WithTable(t, "organization", func() {
		ctx := context.Background()
		created := service.Create(t, CreateSQL, &Organization{Name: "Planned"})

		// defaults to the free tier
		plan, err := PlanOf(ctx, created.ID)
		require.NoError(t, err)
		assert.Equal(t, 0, plan)

		// set and read back
		set, err := SetPlan(ctx, created.ID, 2)
		require.NoError(t, err)
		assert.Equal(t, 2, set)

		plan, err = PlanOf(ctx, created.ID)
		require.NoError(t, err)
		assert.Equal(t, 2, plan)

		// a retrieved org reports its plan
		retrieved := service.Retrieve(t, RetrieveSQL, created.ID.String())
		assert.Equal(t, 2, retrieved.Plan)

		// negative plan is rejected; unknown org is not found
		_, err = SetPlan(ctx, created.ID, -1)
		assert.Error(t, err)
		_, err = PlanOf(ctx, uuid.Must(uuid.NewV4()))
		assert.Error(t, err)
	})
}

func addMembership(t *testing.T, customerID, orgID uuid.UUID, role string) {
	t.Helper()
	conn, err := realdb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), membership.InsertSQL, customerID, orgID, role)
	require.NoError(t, err)
}
