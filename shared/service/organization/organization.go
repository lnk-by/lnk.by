package organization

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/orgchange"
	"github.com/lnk.by/shared/utils"
)

// AdminOrg is the superadmin moderation view of an organization: identity + status + note + the
// running flagged-attempt count by its members.
type AdminOrg struct {
	ID              uuid.UUID    `json:"id"`
	Name            string       `json:"name"`
	Status          utils.Status `json:"status"`
	StatusNote      string       `json:"statusNote"`
	BlockedAttempts int          `json:"blockedAttempts"`
	Plan            int          `json:"plan"`
	CreatedAt       time.Time    `json:"createdAt"`
}

// ListForAdmin returns organizations for the superadmin moderation view, optionally filtered by
// status, newest first.
func ListForAdmin(ctx context.Context, status string) ([]AdminOrg, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx,
		"SELECT id, name, status, status_note, blocked_attempts, plan, created_at FROM organization WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC LIMIT 1000",
		status)
	if err != nil {
		return nil, fmt.Errorf("failed to list organizations: %w", err)
	}
	defer rows.Close()
	out := []AdminOrg{}
	for rows.Next() {
		var o AdminOrg
		if err := rows.Scan(&o.ID, &o.Name, &o.Status, &o.StatusNote, &o.BlockedAttempts, &o.Plan, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan organization: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type Organization struct {
	ID     uuid.UUID    `json:"id"`
	Name   string       `json:"name"`
	Status utils.Status `json:"status"`
	// Plan is the numeric subscription level (0 = free, higher = more entitled). It is
	// managed by the billing/superadmin path, not by the generic create/update, so it is
	// absent from FieldsVals and defaults to 0 at the DB level.
	Plan int `json:"plan"`
	service.Timestamps
}

func (o *Organization) FieldsPtrs() []any {
	return []any{&o.ID, &o.Name, &o.Status, &o.Plan, &o.CreatedAt, &o.UpdatedAt}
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
	CreateSQL   service.CreateSQL[*Organization]   = "INSERT INTO organization (id, name, status) VALUES ($1, $2, $3)" + service.ReturningTimestamps
	RetrieveSQL service.RetrieveSQL[*Organization] = "SELECT id, name, status, plan, created_at, updated_at FROM organization WHERE id = $1 AND status='active' AND ($2::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $2))"
	UpdateSQL   service.UpdateSQL[*Organization]   = "UPDATE organization SET name = $2, status = $3 WHERE id = $1 AND ($4::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $4 AND role = 'admin'))" + service.ReturningTimestamps
	ListSQL     service.ListSQL[*Organization]     = "SELECT id, name, status, plan, created_at, updated_at FROM organization WHERE status = 'active' AND ($1::uuid IS NULL OR id IN (SELECT organization_id FROM membership WHERE customer_id = $1)) OFFSET $2 LIMIT $3"
	// NOTE: deleting an organization is NOT a generic delete — it cascade-deletes content and re-homes
	// stranded members (see tenant.DeleteCascade), so there is no DeleteSQL here on purpose.

	// SetPlanSQL changes only the plan level. It is unscoped: plan changes are a
	// billing/superadmin action (gated at the transport), never self-service.
	SetPlanSQL = "UPDATE organization SET plan = $2 WHERE id = $1 AND status = 'active'"
)

// StatusOf returns an organization's status + moderation note (empty if no such row).
func StatusOf(ctx context.Context, id uuid.UUID) (utils.Status, string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var status utils.Status
	var note string
	switch err := conn.QueryRow(ctx, "SELECT status, status_note FROM organization WHERE id = $1", id).Scan(&status, &note); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", "", nil
	case err != nil:
		return "", "", fmt.Errorf("failed to read organization status: %w", err)
	}
	return status, note, nil
}

// SetStatus sets an organization's status + moderation note (superadmin or auto-moderation).
func SetStatus(ctx context.Context, id uuid.UUID, status utils.Status, note string) error {
	if !utils.ValidStatus(status) {
		return fmt.Errorf("%w: invalid status %q", service.ErrValidation, status)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE organization SET status = $2, status_note = $3 WHERE id = $1", id, status, note)
	if err != nil {
		return fmt.Errorf("failed to set organization status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: organization %v", service.ErrNotFound, id)
	}
	return nil
}

// ExpectedCountry returns an org's configured ISO-3166 alpha-2 geo hint ("" if none or no such row).
// The stats geo step uses it only as a last-resort fallback when a click's country can't otherwise be
// resolved, so this is read on the rare UNKNOWN click, not on every redirect.
func ExpectedCountry(ctx context.Context, id uuid.UUID) string {
	conn, err := db.Get(ctx)
	if err != nil {
		return ""
	}
	defer conn.Release()
	var code string
	if err := conn.QueryRow(ctx, "SELECT expected_country FROM organization WHERE id = $1", id).Scan(&code); err != nil {
		return ""
	}
	return code
}

// SetExpectedCountry sets (or clears, with "") an org's ISO-3166 alpha-2 geo hint. The code is
// normalized to upper-case; an empty string clears the hint. Any value that isn't a known country
// (utils' validCountries) is rejected.
func SetExpectedCountry(ctx context.Context, id uuid.UUID, code string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code != "" && !utils.ValidCountryCode(code) {
		return fmt.Errorf("%w: expected_country must be a known ISO-3166 alpha-2 country code or empty", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE organization SET expected_country = $2 WHERE id = $1", id, code)
	if err != nil {
		return fmt.Errorf("failed to set expected country: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: organization %v", service.ErrNotFound, id)
	}
	return nil
}

// LinkSettings are an organization's defaults for its short links.
type LinkSettings struct {
	// UTMPassthrough is the default for links whose own setting is "inherit": forward the click's
	// utm_* and a QR scan's qr=<ref> to the target (docs/UTM.md). Off unless an admin turns it on.
	UTMPassthrough bool `json:"utmPassthrough"`
}

// GetLinkSettings returns an org's link defaults.
func GetLinkSettings(ctx context.Context, id uuid.UUID) (LinkSettings, error) {
	var ls LinkSettings
	conn, err := db.Get(ctx)
	if err != nil {
		return ls, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	switch err := conn.QueryRow(ctx, "SELECT utm_passthrough FROM organization WHERE id = $1", id).Scan(&ls.UTMPassthrough); {
	case errors.Is(err, pgx.ErrNoRows):
		return ls, fmt.Errorf("%w: organization %v", service.ErrNotFound, id)
	case err != nil:
		return ls, fmt.Errorf("failed to read link settings: %w", err)
	}
	return ls, nil
}

// SetLinkSettings replaces an org's link defaults. Links with their own on/off setting are unaffected.
func SetLinkSettings(ctx context.Context, id uuid.UUID, ls LinkSettings) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx, "UPDATE organization SET utm_passthrough = $2 WHERE id = $1", id, ls.UTMPassthrough)
	if err != nil {
		return fmt.Errorf("failed to set link settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: organization %v", service.ErrNotFound, id)
	}
	return nil
}

// BumpBlocked increments an org's running count of flagged URL-creation attempts by its members.
func BumpBlocked(ctx context.Context, id uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var n int
	if err := conn.QueryRow(ctx, "UPDATE organization SET blocked_attempts = blocked_attempts + 1 WHERE id = $1 RETURNING blocked_attempts", id).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to bump blocked attempts: %w", err)
	}
	return n, nil
}

// PlanOf returns the numeric plan level of an active organization. A missing or
// cancelled org is ErrNotFound.
func PlanOf(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var plan int
	switch err := conn.QueryRow(ctx, "SELECT plan FROM organization WHERE id = $1 AND status = 'active'", orgID).Scan(&plan); {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
	case err != nil:
		return 0, fmt.Errorf("failed to read organization plan: %w", err)
	}
	return plan, nil
}

// SetPlan updates an organization's plan level and returns the new value. Caller must
// have already authorized the change (superadmin / billing).
func SetPlan(ctx context.Context, orgID uuid.UUID, plan int) (int, error) {
	if plan < 0 {
		return 0, fmt.Errorf("%w: plan must be >= 0", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, SetPlanSQL, orgID, plan)
	if err != nil {
		return 0, fmt.Errorf("failed to set organization plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return 0, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
	}
	orgchange.Changed(orgID) // other limits: re-check the organization's alerts (docs/INBOX.md)
	return plan, nil
}

// ReactivateTx turns a blocked organization active again inside the caller's transaction (an approved
// appeal, docs/REQUESTS.md) and resets its flagged-attempt counter. ErrNotFound when it isn't blocked.
func ReactivateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, "UPDATE organization SET status = $2, status_note = '', blocked_attempts = 0 WHERE id = $1 AND status = $3",
		id, utils.StatusActive, utils.StatusBlocked)
	if err != nil {
		return fmt.Errorf("failed to reactivate the organization: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: blocked organization %v", service.ErrNotFound, id)
	}
	return nil
}
