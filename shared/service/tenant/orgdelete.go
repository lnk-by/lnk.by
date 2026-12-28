package tenant

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/referral"
)

// defaultOrgName is the personal organization a user gets at registration and, via auto-heal, again
// whenever a delete/move would otherwise leave them with no organization (the "no org-less state"
// invariant). Kept in one place so both paths stay in sync.
const defaultOrgName = "My organization"

// MemberImpact is one member of an organization that is about to be deleted.
type MemberImpact struct {
	CustomerID uuid.UUID `json:"customerId"`
	Name       string    `json:"name"`
	Email      string    `json:"email"`
	Role       string    `json:"role"`
	// Stranded is true when this is the member's ONLY organization, so deleting it would leave them
	// with none — they'll be given a fresh personal org on delete.
	Stranded bool `json:"stranded"`
}

// ContentCounts is a tally of an organization's movable/deletable content.
type ContentCounts struct {
	ShortURLs    int `json:"shortURLs"`
	Campaigns    int `json:"campaigns"`
	LandingPages int `json:"landingPages"`
	Routers      int `json:"routers"`
}

// OrgDeleteImpact is the full blast radius of deleting an organization — who loses access and how
// much content disappears — used to drive the confirmation UI.
type OrgDeleteImpact struct {
	Status  string         `json:"status"`
	Members []MemberImpact `json:"members"`
	Content ContentCounts  `json:"content"`
}

// HealedMember records a member who was re-homed into a fresh personal org during a cascade delete.
type HealedMember struct {
	CustomerID uuid.UUID `json:"customerId"`
	NewOrgID   uuid.UUID `json:"newOrgId"`
}

// strandedSQL is the predicate "this org is customer m.customer_id's only one". Deleting it would
// leave them with zero memberships.
const strandedSQL = "(SELECT count(*) FROM membership m2 WHERE m2.customer_id = m.customer_id) = 1"

// DeleteImpact gathers who and what deleting orgID would affect.
func DeleteImpact(ctx context.Context, orgID uuid.UUID) (*OrgDeleteImpact, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	out := &OrgDeleteImpact{Members: []MemberImpact{}}
	if err := conn.QueryRow(ctx, "SELECT status FROM organization WHERE id = $1", orgID).Scan(&out.Status); err != nil {
		return nil, fmt.Errorf("failed to read organization: %w", err)
	}

	rows, err := conn.Query(ctx,
		"SELECT m.customer_id, c.name, c.email, m.role, "+strandedSQL+" AS stranded "+
			"FROM membership m JOIN customer c ON c.id = m.customer_id "+
			"WHERE m.organization_id = $1 ORDER BY m.role DESC, c.email", orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to list members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var mi MemberImpact
		if err := rows.Scan(&mi.CustomerID, &mi.Name, &mi.Email, &mi.Role, &mi.Stranded); err != nil {
			return nil, fmt.Errorf("failed to scan member: %w", err)
		}
		out.Members = append(out.Members, mi)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	for _, c := range []struct {
		dst *int
		sql string
	}{
		{&out.Content.ShortURLs, "SELECT count(*) FROM shorturl WHERE organization_id = $1"},
		{&out.Content.Campaigns, "SELECT count(*) FROM campaign WHERE organization_id = $1"},
		{&out.Content.LandingPages, "SELECT count(*) FROM landingpage WHERE organization_id = $1"},
		{&out.Content.Routers, "SELECT count(*) FROM router WHERE organization_id = $1"},
	} {
		if err := conn.QueryRow(ctx, c.sql, orgID).Scan(c.dst); err != nil {
			return nil, fmt.Errorf("failed to count content: %w", err)
		}
	}
	return out, nil
}

// MoveContent re-parents all of sourceOrg's content (links, campaigns, landing pages, routers) to
// targetOrg in one transaction. Members are not moved — membership is separate. Returns how many
// rows of each type moved.
func MoveContent(ctx context.Context, sourceOrg, targetOrg uuid.UUID) (ContentCounts, error) {
	var cc ContentCounts
	if sourceOrg == targetOrg {
		return cc, fmt.Errorf("%w: cannot move content to the same organization", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return cc, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return cc, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	for _, m := range []struct {
		dst *int
		sql string
	}{
		{&cc.ShortURLs, "UPDATE shorturl SET organization_id = $2 WHERE organization_id = $1"},
		{&cc.Campaigns, "UPDATE campaign SET organization_id = $2 WHERE organization_id = $1"},
		{&cc.LandingPages, "UPDATE landingpage SET organization_id = $2 WHERE organization_id = $1"},
		{&cc.Routers, "UPDATE router SET organization_id = $2 WHERE organization_id = $1"},
	} {
		tag, err := tx.Exec(ctx, m.sql, sourceOrg, targetOrg)
		if err != nil {
			return cc, fmt.Errorf("failed to move content: %w", err)
		}
		*m.dst = int(tag.RowsAffected())
	}
	// the stored uploads (page images, preview images) follow the content and count against the target
	if _, err := tx.Exec(ctx, "UPDATE upload SET organization_id = $2 WHERE organization_id = $1", sourceOrg, targetOrg); err != nil {
		return cc, fmt.Errorf("failed to move uploads: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return cc, fmt.Errorf("failed to commit content move: %w", err)
	}
	return cc, nil
}

// DeleteCascade deletes an organization and ALL its content, then re-homes every member who would be
// left with no organization into a fresh personal one — all in a single transaction. Returns the
// re-homed members (so the caller can, e.g., switch the acting user to their new org).
func DeleteCascade(ctx context.Context, orgID uuid.UUID) ([]HealedMember, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	// Capture members that would be stranded BEFORE the membership rows cascade away.
	stranded := []uuid.UUID{}
	rows, err := tx.Query(ctx,
		"SELECT m.customer_id FROM membership m WHERE m.organization_id = $1 AND "+strandedSQL, orgID)
	if err != nil {
		return nil, fmt.Errorf("failed to find stranded members: %w", err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("failed to scan stranded member: %w", err)
		}
		stranded = append(stranded, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The org's own entitlement override bundle (organization.entitlement_id) is a leaf nothing else
	// points to; capture it now so we can delete it after the org and not leak it.
	var bundleID *string
	var orgName string
	var orgPlan int
	if err := tx.QueryRow(ctx, "SELECT entitlement_id, name, plan FROM organization WHERE id = $1", orgID).Scan(&bundleID, &orgName, &orgPlan); err != nil {
		return nil, fmt.Errorf("failed to read organization bundle: %w", err)
	}

	// Delete content in FK-safe order (shorturl first — it references campaign; its qr/preview/stats
	// cascade by key), then the org itself (membership + protected_entry cascade; blocked_attempt
	// detaches via SET NULL, preserving moderation evidence).
	// Referral bonus: referrals earning for this organization end; one it paid for is paused (docs/REFERRALS.md).
	if err := referral.OnOrgDeletedTx(ctx, tx, orgID, time.Now()); err != nil {
		return nil, err
	}
	for _, sql := range []string{
		"DELETE FROM shorturl WHERE organization_id = $1",
		"DELETE FROM campaign WHERE organization_id = $1",
		"DELETE FROM landingpage WHERE organization_id = $1",
		"DELETE FROM router WHERE organization_id = $1",
		"DELETE FROM sealed_context WHERE organization_id = $1",
		"DELETE FROM visitor_secret WHERE org_id = $1",
		"DELETE FROM exit_event WHERE org_id = $1", // flows (docs/FLOWS.md); the triggers on landingpage/router cover them too
		"DELETE FROM organization WHERE id = $1",
	} {
		if _, err := tx.Exec(ctx, sql, orgID); err != nil {
			return nil, fmt.Errorf("cascade delete failed (%q): %w", sql, err)
		}
	}
	// Now that the org row (and its FK to the bundle) is gone, drop the orphaned bundle.
	if bundleID != nil {
		if _, err := tx.Exec(ctx, "DELETE FROM entitlement WHERE id = $1", *bundleID); err != nil {
			return nil, fmt.Errorf("failed to delete organization bundle: %w", err)
		}
	}

	// Auto-heal: every stranded member gets a fresh personal org so no one is left org-less.
	healed := make([]HealedMember, 0, len(stranded))
	for _, cid := range stranded {
		o, err := createOrgTx(ctx, tx, defaultOrgName, cid)
		if err != nil {
			return nil, fmt.Errorf("failed to re-home stranded member: %w", err)
		}
		healed = append(healed, HealedMember{CustomerID: cid, NewOrgID: o.ID})
	}

	// The audit entry commits with the deletion. It is platform-level (the organization is gone); the org's
	// own entries stay for the grace period (AUDIT_DELETED_ORG_DAYS) and are then purged by the audit job.
	if err := audit.Record(ctx, tx, audit.Entry{
		Action: "org.deleted", ObjectType: "organization", ObjectID: orgID.String(), ObjectLabel: orgName,
		Changes: audit.Fields(map[string]any{"name": orgName, "plan": orgPlan, "rehomedMembers": len(stranded)}),
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit cascade delete: %w", err)
	}
	return healed, nil
}
