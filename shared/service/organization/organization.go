package organization

import (
	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/utils"
)

type Organization struct {
	ID     uuid.UUID    `json:"id"`
	Name   string       `json:"name"`
	Status utils.Status `json:"status"`
	service.Timestamps
}

func (o *Organization) FieldsPtrs() []any {
	return []any{&o.ID, &o.Name, &o.Status, &o.CreatedAt, &o.UpdatedAt}
}

func (o *Organization) FieldsVals() []any {
	return []any{o.ID, o.Name, o.Status}
}

func (c *Organization) ParseID(idString string) (uuid.UUID, error) {
	return uuid.FromString(idString)
}

func (c *Organization) WithID(id uuid.UUID) {
	c.ID = id
}

func (o *Organization) Validate() error {
	switch {
	case o.Name == "":
		return service.ErrNameRequired
	case o.ID != uuid.Nil:
		return service.ErrIDManagedByServer
	default:
		return nil
	}
}

func (o *Organization) Generate() {
	o.ID = service.UUID()

	if o.Status == "" {
		o.Status = utils.StatusActive
	}
}

// Organizations are scoped by membership (callers bind the principal id; superadmin
// binds nil to bypass). Read/list require any membership; update/delete require the
// 'admin' role. CreateSQL is used inside the create-org transaction (see the server),
// which also inserts the creator's admin membership.
var (
	CreateSQL   service.CreateSQL[*Organization]   = "INSERT INTO organization (id, name, status) VALUES ($1, $2, $3)"
	RetrieveSQL service.RetrieveSQL[*Organization] = "SELECT id, name, status, created_at, updated_at FROM organization WHERE id = $1 AND status='active' AND ($2::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $2))"
	UpdateSQL   service.UpdateSQL[*Organization]   = "UPDATE organization SET name = $2, status = $3 WHERE id = $1 AND ($4::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $4 AND role = 'admin'))"
	DeleteSQL   service.DeleteSQL[*Organization]   = "DELETE FROM organization WHERE id = $1 AND ($2::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $2 AND role = 'admin'))"
	ListSQL     service.ListSQL[*Organization]     = "SELECT id, name, status, created_at, updated_at FROM organization WHERE status = 'active' AND ($1::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $1)) OFFSET $2 LIMIT $3"
)
