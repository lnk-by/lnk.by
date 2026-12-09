package landingpage

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/utils"
)

type LandingPage struct {
	ID             uuid.UUID              `json:"id"`
	Name           string                 `json:"name"`
	Template       string                 `json:"template"`      // the HTML file name
	Style          string                 `json:"style"`         // the CSS file name
	Configuration  map[string]interface{} `json:"configuration"` // stored as a JSON file
	OrganizationID *uuid.UUID             `json:"organizationId"`
	CustomerID     *uuid.UUID             `json:"customerId"`
	Status         utils.Status           `json:"status"`
	service.Timestamps
}

func (p *LandingPage) FieldsPtrs() []any {
	return []any{&p.ID, &p.Name, &p.Template, &p.Style, &p.OrganizationID, &p.CustomerID, &p.Status, &p.CreatedAt, &p.UpdatedAt}
}

func (p *LandingPage) FieldsVals() []any {
	return []any{p.ID, p.Name, p.Template, p.Style, p.OrganizationID, p.CustomerID, p.Status}
}

// SetOwner stamps the server-side owner (active org + creating user) on create,
// overriding any client-supplied values. customer_id is created_by metadata only.
func (p *LandingPage) SetOwner(orgID, customerID *uuid.UUID) {
	p.OrganizationID = orgID
	p.CustomerID = customerID
}

func (p *LandingPage) Owner() (orgID, customerID *uuid.UUID) {
	return p.OrganizationID, p.CustomerID
}

func (p *LandingPage) ParseID(idString string) (uuid.UUID, error) {
	return uuid.FromString(idString)
}

func (p *LandingPage) WithID(id uuid.UUID) {
	p.ID = id
}

func (p *LandingPage) Validate() error {
	switch {
	case p.Name == "":
		return service.ErrNameRequired
	case p.ID != uuid.Nil:
		return service.ErrIDManagedByServer
	case p.Template == "":
		return errors.New("template is required")
	default:
		return nil
	}
}

func (p *LandingPage) Generate() {
	p.ID = service.UUID()

	if p.Status == "" {
		p.Status = utils.StatusActive
	}
}

// The ($N::uuid IS NULL OR organization_id = $N) clause is the authorization scope:
// callers bind the active org (a nil scope, for superadmin, disables the filter).
var (
	CreateSQL   service.CreateSQL[*LandingPage]   = "INSERT INTO landingpage (id, name, template, style, organization_id, customer_id, status) VALUES ($1, $2, $3, $4, $5, $6, $7)"
	RetrieveSQL service.RetrieveSQL[*LandingPage] = "SELECT id, name, template, style, organization_id, customer_id, status, created_at, updated_at FROM landingpage WHERE id = $1 AND status='active' AND ($2::uuid IS NULL OR organization_id = $2)"
	UpdateSQL   service.UpdateSQL[*LandingPage]   = "UPDATE landingpage SET name = $2, template = $3, style = $4, organization_id = $5, customer_id = $6, status = $7 WHERE id = $1 AND ($8::uuid IS NULL OR organization_id = $8)"
	DeleteSQL   service.DeleteSQL[*LandingPage]   = "DELETE FROM landingpage WHERE id = $1 AND ($2::uuid IS NULL OR organization_id = $2)"
	ListSQL     service.ListSQL[*LandingPage]     = `
		SELECT id, name, template, style, organization_id, customer_id, status, created_at, updated_at
		FROM landingpage
		WHERE status = 'active'
		AND ($1::uuid IS NULL OR organization_id = $1)
		AND now() BETWEEN valid_from AND valid_until
		OFFSET $2 LIMIT $3
	`
)

func SetConfiguration(ctx context.Context, page *LandingPage) (*LandingPage, error) {
	if err := ReadConfiguration(ctx, getConfigurationPath(page.ID), &page.Configuration); err != nil {
		return page, err
	}
	return page, nil
}

func StoreConfiguration(ctx context.Context, page *LandingPage) error {
	return WriteConfiguration(ctx, getConfigurationPath(page.ID), page.Configuration)
}

func DeleteConfiguration(ctx context.Context, id uuid.UUID) error {
	return store.Delete(ctx, getConfigurationPath(id))
}

func getConfigurationPath(id uuid.UUID) string {
	return fmt.Sprintf("landingpages/conf/%s.json", id)
}

func CreateLandingPage(ctx context.Context, body string, orgID, userID *uuid.UUID) (*LandingPage, error) {
	page, err := service.Parse[*LandingPage](ctx, []byte(body))
	if err != nil {
		return nil, err
	}
	page.SetOwner(orgID, userID)
	created, err := service.CreateRecord(ctx, CreateSQL, page, 0)
	if err != nil {
		return nil, err
	}

	if err := WriteConfiguration(ctx, getConfigurationPath(created.ID), created.Configuration); err != nil {
		return nil, fmt.Errorf("storing configuration: %w", err)
	}

	return created, nil
}
