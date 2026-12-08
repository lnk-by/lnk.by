package customer

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/organization"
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
	db.WithTable(t, "customer", func() {
		customers := service.List(t, ListSQL, nil, 0, 10)
		assert.Equal(t, 0, len(customers))
	})
}

func TestCRUDL(t *testing.T) {
	email := "adam@human.net"
	email2 := "adam@robot.net"
	name := "Adam"

	db.WithTables(t, []string{"customer", "organization"}, func() {
		// ListSQL returns customers that share the caller's organization, so the
		// customer under test must belong to an organization.
		org := service.Create(t, organization.CreateSQL, &organization.Organization{Name: "Acme"})
		adam := Customer{Email: email, Name: name, OrganizationID: &org.ID}

		created := service.Create(t, CreateSQL, &adam)
		assert.Equal(t, email, created.Email)
		assert.Equal(t, name, created.Name)
		assert.Equal(t, &org.ID, created.OrganizationID)
		assert.Equal(t, utils.StatusActive, created.Status)

		retrieved := service.Retrieve(t, RetrieveSQL, created.ID.String())
		assert.False(t, retrieved.CreatedAt.IsZero())
		assert.False(t, retrieved.UpdatedAt.IsZero())
		retrieved.CreatedAt, retrieved.UpdatedAt = time.Time{}, time.Time{} // DB-managed; normalize for comparison
		assert.Equal(t, created, retrieved)

		id := retrieved.ID
		retrieved.ID = uuid.Nil
		retrieved.Email = email2

		updated := service.Update(t, UpdateSQL, id.String(), retrieved)
		assert.Equal(t, id, updated.ID)
		assert.Equal(t, email2, updated.Email)
		assert.Equal(t, name, updated.Name)
		assert.Equal(t, &org.ID, updated.OrganizationID)
		assert.Equal(t, utils.StatusActive, updated.Status)

		// listing as the customer itself returns the org's members (just itself here)
		listed := service.List(t, ListSQL, &id, 0, 10)
		assert.Len(t, listed, 1)
		listed[0].CreatedAt, listed[0].UpdatedAt = time.Time{}, time.Time{}
		assert.Equal(t, updated, listed[0])

		service.Delete(t, DeleteSQL, id.String())

		listed = service.List(t, ListSQL, &id, 0, 10)
		assert.Len(t, listed, 0)
	})
}
