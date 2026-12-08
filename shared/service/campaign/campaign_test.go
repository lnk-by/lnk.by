package campaign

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
	db.WithTable(t, "campaign", func() {
		campaigns := service.List(t, ListSQL, nil, 0, 10)
		assert.Equal(t, 0, len(campaigns))
	})
}

func TestCRUDL(t *testing.T) {
	name := "NewYear"
	name2 := "Hanukah"

	db.WithTables(t, []string{"campaign", "customer"}, func() {
		// A campaign is listed by its owning customer (ListSQL filters customer_id),
		// and campaign.customer_id has a FK to customer, so create an owner first.
		owner := service.Create(t, customer.CreateSQL, &customer.Customer{Email: "owner@example.com", Name: "Owner"})

		adam := Campaign{Name: name, CustomerID: &owner.ID}
		created := service.Create(t, CreateSQL, &adam)
		assert.Equal(t, name, created.Name)
		assert.Nil(t, created.OrganizationID)
		assert.Equal(t, &owner.ID, created.CustomerID)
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
		assert.Nil(t, updated.OrganizationID)
		assert.Equal(t, &owner.ID, updated.CustomerID)
		assert.Equal(t, utils.StatusActive, updated.Status)

		listed := service.List(t, ListSQL, &owner.ID, 0, 10)
		assert.Len(t, listed, 1)
		listed[0].CreatedAt, listed[0].UpdatedAt = time.Time{}, time.Time{}
		assert.Equal(t, updated, listed[0])

		// a different user sees nothing (scoping)
		stranger := uuid.Must(uuid.NewV4())
		assert.Len(t, service.List(t, ListSQL, &stranger, 0, 10), 0)

		service.Delete(t, DeleteSQL, id.String())

		listed = service.List(t, ListSQL, &owner.ID, 0, 10)
		assert.Len(t, listed, 0)
	})
}
