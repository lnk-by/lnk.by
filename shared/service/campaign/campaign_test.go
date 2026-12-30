package campaign

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service/customer"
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
	db.WithTable(t, "campaign", func() {
		campaigns := service.List(t, ListSQL, nil, 0, 10)
		assert.Equal(t, 0, len(campaigns))
	})
}

func TestCRUDL(t *testing.T) {
	name := "NewYear"
	name2 := "Hanukah"

	db.WithTables(t, []string{"campaign", "customer", "organization"}, func() {
		// A campaign is org-owned (ListSQL filters organization_id) and carries its
		// creator as customer_id; both have FKs, so create the org and owner first.
		org := service.Create(t, organization.CreateSQL, &organization.Organization{Name: "Acme"})
		owner := service.Create(t, customer.CreateSQL, &customer.Customer{Email: "owner@example.com", Name: "Owner"})

		adam := Campaign{Name: name, OrganizationID: &org.ID, CustomerID: &owner.ID}
		created := service.Create(t, CreateSQL, &adam)
		assert.Equal(t, name, created.Name)
		assert.Equal(t, &org.ID, created.OrganizationID)
		assert.Equal(t, &owner.ID, created.CustomerID)
		assert.Equal(t, utils.StatusActive, created.Status)

		// The DB-managed timestamps come back from the create itself, not only from a later read.
		assert.WithinDuration(t, time.Now(), created.CreatedAt, time.Minute)
		assert.Equal(t, created.CreatedAt, created.UpdatedAt)
		assert.WithinDuration(t, time.Now(), created.ValidFrom, time.Minute) // the validity window is DB-defaulted too
		assert.True(t, created.ValidUntil.After(created.ValidFrom))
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
		assert.Equal(t, &org.ID, updated.OrganizationID)
		assert.Equal(t, &owner.ID, updated.CustomerID)
		assert.Equal(t, utils.StatusActive, updated.Status)

		listed := service.List(t, ListSQL, &org.ID, 0, 10)
		assert.Len(t, listed, 1)
		assert.Equal(t, updated, listed[0])

		// a different org sees nothing (scoping)
		strangerOrg := uuid.Must(uuid.NewV4())
		assert.Len(t, service.List(t, ListSQL, &strangerOrg, 0, 10), 0)

		service.DeleteScoped(t, DeleteSQL, id.String(), nil, nil)

		listed = service.List(t, ListSQL, &org.ID, 0, 10)
		assert.Len(t, listed, 0)
	})
}
