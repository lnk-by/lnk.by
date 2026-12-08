package organization

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/test/service"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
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

	db.WithTables(t, []string{"customer", "organization"}, func() {
		org := Organization{Name: name}
		created := service.Create(t, CreateSQL, &org)
		assert.Equal(t, name, created.Name)
		assert.Equal(t, utils.StatusActive, created.Status)

		retrieved := service.Retrieve(t, RetrieveSQL, created.ID.String())
		assert.False(t, retrieved.CreatedAt.IsZero())
		assert.False(t, retrieved.UpdatedAt.IsZero())
		retrieved.CreatedAt, retrieved.UpdatedAt = time.Time{}, time.Time{} // DB-managed; normalize for comparison
		assert.Equal(t, created, retrieved)

		id := retrieved.ID
		retrieved.ID = uuid.Nil
		retrieved.Name = name2

		updated := service.Update(t, UpdateSQL, id.String(), retrieved)
		assert.Equal(t, id, updated.ID)
		assert.Equal(t, name2, updated.Name)
		assert.Equal(t, utils.StatusActive, updated.Status)

		// An organization is listed via a customer that belongs to it, so add a member.
		member := service.Create(t, customer.CreateSQL, &customer.Customer{
			Email: "member@example.com", Name: "Member", OrganizationID: &id,
		})

		listed := service.List(t, ListSQL, &member.ID, 0, 10)
		assert.Len(t, listed, 1)
		listed[0].CreatedAt, listed[0].UpdatedAt = time.Time{}, time.Time{}
		assert.Equal(t, updated, listed[0])

		// delete the member before the organization it references (FK)
		service.Delete(t, customer.DeleteSQL, member.ID.String())
		service.Delete(t, DeleteSQL, id.String())

		listed = service.List(t, ListSQL, &member.ID, 0, 10)
		assert.Len(t, listed, 0)
	})
}
