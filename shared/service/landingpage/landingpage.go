package landingpage

import (
	"context"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/utils"
)

type LandingPage struct {
	ID             uuid.UUID    `json:"id"`
	Name           string       `json:"name"`
	Template       string       `json:"template"` // which layout the page is generated from
	Style          string       `json:"style"`    // legacy style name; theming now lives in Config
	Configuration  Config       `json:"configuration"`
	OrganizationID *uuid.UUID   `json:"organizationId"`
	CustomerID     *uuid.UUID   `json:"customerId"`
	Status         utils.Status `json:"status"`
	// RouterID attaches a router whose branches become the page's buttons. Read here but written
	// only via SetRouter (a dedicated attach endpoint), so a normal page save never clobbers it.
	RouterID *uuid.UUID `json:"routerId"`
	// URL is where the page opens: the public path of the baked static page, or for a private page
	// (Private) the owners' view path with a view token. Computed, not stored.
	URL string `json:"url,omitempty"`
	// Private: a password-protected link points at the page, so it is kept out of public storage and
	// served by the app only after the link's unlock (placement.go). Read-only.
	Private bool `json:"private"`
	service.Timestamps
}

func (p *LandingPage) FieldsPtrs() []any {
	return []any{&p.ID, &p.Name, &p.Template, &p.Style, &p.OrganizationID, &p.CustomerID, &p.Status, &p.Configuration, &p.RouterID, &p.Private, &p.CreatedAt, &p.UpdatedAt}
}

func (p *LandingPage) FieldsVals() []any {
	return []any{p.ID, p.Name, p.Template, p.Style, p.OrganizationID, p.CustomerID, p.Status, p.Configuration}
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
// callers bind the active org (a nil scope, for superadmin, disables the filter). config is
// the editable page data (JSONB); the served page is a baked static HTML generated from it.
var (
	CreateSQL   service.CreateSQL[*LandingPage]   = "INSERT INTO landingpage (id, name, template, style, organization_id, customer_id, status, config) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)" + service.ReturningTimestamps
	RetrieveSQL service.RetrieveSQL[*LandingPage] = "SELECT id, name, template, style, organization_id, customer_id, status, config, router_id, private, created_at, updated_at FROM landingpage WHERE id = $1 AND status='active' AND ($2::uuid IS NULL OR organization_id = $2)"
	// The editor's PUT carries no status, so keep the existing one when $7 is empty (an empty
	// status would violate the status CHECK constraint).
	UpdateSQL   service.UpdateSQL[*LandingPage]   = "UPDATE landingpage SET name = $2, template = $3, style = $4, organization_id = $5, customer_id = $6, status = COALESCE(NULLIF($7, ''), status), config = $8 WHERE id = $1 AND ($9::uuid IS NULL OR organization_id = $9)" + service.ReturningTimestamps
	// $2 = org scope; $3 = owner scope (customer_id) — nil for an org admin, so only the creator or
	// an admin can delete (matches short URLs).
	DeleteSQL   service.DeleteSQL[*LandingPage]   = "DELETE FROM landingpage WHERE id = $1 AND ($2::uuid IS NULL OR organization_id = $2) AND ($3::uuid IS NULL OR customer_id = $3)"
	ListSQL     service.ListSQL[*LandingPage]     = `
		SELECT id, name, template, style, organization_id, customer_id, status, config, router_id, private, created_at, updated_at
		FROM landingpage
		WHERE status = 'active'
		AND ($1::uuid IS NULL OR organization_id = $1)
		AND now() BETWEEN valid_from AND valid_until
		OFFSET $2 LIMIT $3
	`
)

// SetRouter attaches (routerID non-nil) or detaches (nil) the router a page sources its buttons
// from, touching only that column — no re-bake needed since buttons are resolved live by page id.
func SetRouter(ctx context.Context, pageID string, routerID, orgScope *uuid.UUID) error {
	pid, err := uuid.FromString(pageID)
	if err != nil {
		return fmt.Errorf("%w: landing page %s", service.ErrNotFound, pageID)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx,
		"UPDATE landingpage SET router_id = $2, updated_at = now() WHERE id = $1 AND status != 'deleted' AND ($3::uuid IS NULL OR organization_id = $3)",
		pid, routerID, orgScope)
	if err != nil {
		return fmt.Errorf("failed to set router for page %s: %w", pageID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: landing page %s", service.ErrNotFound, pageID)
	}
	return nil
}

// CreateLandingPage parses the page, stamps the owner, stores it (config and all) in the DB,
// then publishes the baked static HTML.
func CreateLandingPage(ctx context.Context, body string, orgID, userID *uuid.UUID) (*LandingPage, error) {
	page, err := service.Parse[*LandingPage](ctx, []byte(body))
	if err != nil {
		return nil, err
	}
	page.SetOwner(orgID, userID)
	applyDefaults(page) // seed the template's defaults for any config key the body didn't set

	created, err := service.CreateRecord(ctx, CreateSQL, page, 0)
	if err != nil {
		return nil, err
	}

	if err := Publish(ctx, created); err != nil {
		return nil, err
	}
	return created, nil
}

// applyDefaults seeds the page's template defaults into its config for any key the request did
// not set, so a freshly created page renders styled (especially colours) rather than blank.
func applyDefaults(page *LandingPage) {
	tmpl, ok := TemplateByName(page.Template)
	if !ok || len(tmpl.Defaults) == 0 {
		return
	}
	if page.Configuration == nil {
		page.Configuration = Config{}
	}
	for k, v := range tmpl.Defaults {
		if _, exists := page.Configuration[k]; !exists {
			page.Configuration[k] = v
		}
	}
}

// CountForOrg returns how many active landing pages an organization has — for the plan quota.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM landingpage WHERE organization_id = $1 AND status = 'active'", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count landing pages for organization %v: %w", orgID, err)
	}
	return n, nil
}
