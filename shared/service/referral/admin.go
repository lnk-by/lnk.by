package referral

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/mailer"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/entitlement"
)

// Get loads one referral (superadmin view: invitee unmasked, referrer and paying organization shown).
func Get(ctx context.Context, id uuid.UUID) (*Referral, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	r, err := loadReferral(ctx, conn, id, false)
	if err != nil {
		return nil, err
	}
	r.Invitee = r.inviteeEmail
	return r, attachBonus(ctx, conn, []*Referral{r})
}

// AdminFilter narrows the superadmin list.
type AdminFilter struct {
	Status string
	Reason string
	Org    *uuid.UUID
	Query  string // referrer or invitee email substring
	Limit  int
	Offset int
}

// AdminList returns referrals across the platform, newest first, and the total.
func AdminList(ctx context.Context, f AdminFilter) ([]*Referral, int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	where := ` WHERE ($1 = '' OR r.status = $1) AND ($2 = '' OR r.reason = $2) AND ($3::uuid IS NULL OR r.bonus_org_id = $3 OR r.paying_org_id = $3)
		AND ($4 = '' OR c.email ILIKE '%' || $4 || '%' OR r.invitee_email ILIKE '%' || $4 || '%')`
	args := []any{f.Status, f.Reason, f.Org, strings.TrimSpace(f.Query)}
	var total int
	if err := conn.QueryRow(ctx, "SELECT count(*)"+referralFrom+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count referrals: %w", err)
	}
	rows, err := conn.Query(ctx, "SELECT "+referralCols+referralFrom+where+" ORDER BY r.created_at DESC LIMIT $5 OFFSET $6", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list referrals: %w", err)
	}
	list, err := collect(rows)
	if err != nil {
		return nil, 0, err
	}
	for _, r := range list {
		r.Invitee = r.inviteeEmail
	}
	return list, total, attachBonus(ctx, conn, list)
}

// --- grants ----------------------------------------------------------------------------------------------

// Grant is one row of additive capacity on an organization.
type Grant struct {
	ID         uuid.UUID  `json:"id"`
	OrgID      uuid.UUID  `json:"orgId"`
	Feature    string     `json:"feature"` // entitlement column
	Field      string     `json:"field"`   // entitlement JSON name
	Delta      *int       `json:"delta"`
	Flag       *bool      `json:"flag"`
	SourceKind string     `json:"sourceKind"`
	SourceID   *uuid.UUID `json:"sourceId"`
	Status     string     `json:"status"`
	ValidUntil *time.Time `json:"validUntil"`
	Note       *string    `json:"note,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// ListGrants returns an organization's grants (all statuses, newest first).
func ListGrants(ctx context.Context, org uuid.UUID) ([]Grant, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, `SELECT id, org_id, feature, delta, flag, source_kind, source_id, status, valid_until, note, created_at
		FROM entitlement_grant WHERE org_id = $1 ORDER BY (status = 'active') DESC, created_at DESC LIMIT 500`, org)
	if err != nil {
		return nil, fmt.Errorf("failed to list grants: %w", err)
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.ID, &g.OrgID, &g.Feature, &g.Delta, &g.Flag, &g.SourceKind, &g.SourceID, &g.Status, &g.ValidUntil, &g.Note, &g.CreatedAt); err != nil {
			return nil, err
		}
		g.Field = jsonName(g.Feature)
		out = append(out, g)
	}
	return out, rows.Err()
}

// GrantInput is a superadmin's additive comp: a numeric delta or a flag, optionally until a date.
type GrantInput struct {
	Feature    string     `json:"feature"` // entitlement column or JSON name
	Delta      *int       `json:"delta"`
	Flag       *bool      `json:"flag"`
	ValidUntil *time.Time `json:"validUntil"`
	Note       string     `json:"note"`
}

// AddGrant records a superadmin comp on an organization. Unlike an entitlement override it adds to the
// plan and survives plan changes.
func AddGrant(ctx context.Context, org uuid.UUID, in GrantInput, by uuid.UUID, now time.Time) (*Grant, error) {
	var id uuid.UUID
	err := withTx(ctx, func(tx pgx.Tx) error {
		var err error
		id, err = AddGrantTx(ctx, tx, org, in, by, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	gs, err := ListGrants(ctx, org)
	if err != nil {
		return nil, err
	}
	for i := range gs {
		if gs[i].ID == id {
			return &gs[i], nil
		}
	}
	return nil, fmt.Errorf("%w: grant %v", service.ErrNotFound, id)
}

// AddGrantTx is AddGrant inside the caller's transaction (an approved custom-plan request applies its comps
// with the decision, docs/REQUESTS.md), with its grant.created audit entry. It returns the new grant's id.
func AddGrantTx(ctx context.Context, tx pgx.Tx, org uuid.UUID, in GrantInput, by uuid.UUID, now time.Time) (uuid.UUID, error) {
	f, ok := entitlement.GrantFeatureByColumn(in.Feature)
	if !ok {
		for _, x := range entitlement.GrantFeatures {
			if x.JSON == in.Feature {
				f, ok = x, true
			}
		}
	}
	if !ok {
		return uuid.Nil, fmt.Errorf("%w: %q can't be granted", service.ErrValidation, in.Feature)
	}
	if f.Bool {
		if in.Delta != nil {
			return uuid.Nil, fmt.Errorf("%w: %s is on/off: give flag, not delta", service.ErrValidation, f.Column)
		}
		t := true
		in.Flag = &t
	} else {
		if in.Delta == nil || *in.Delta <= 0 || in.Flag != nil {
			return uuid.Nil, fmt.Errorf("%w: %s needs a delta > 0", service.ErrValidation, f.Column)
		}
	}
	if in.ValidUntil != nil && !in.ValidUntil.After(now) {
		return uuid.Nil, fmt.Errorf("%w: validUntil must be in the future", service.ErrValidation)
	}
	id, err := uuid.NewV4()
	if err != nil {
		return uuid.Nil, err
	}
	var note *string
	if s := strings.TrimSpace(in.Note); s != "" {
		note = &s
	}
	var createdBy any
	if by != uuid.Nil {
		createdBy = by
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entitlement_grant (id, org_id, feature, delta, flag, source_kind, status, valid_until, note, created_by)
		VALUES ($1, $2, $3, $4, $5, 'superadmin', 'active', $6, $7, $8)`, id, org, f.Column, in.Delta, in.Flag, in.ValidUntil, note, createdBy); err != nil {
		var pgErr interface{ SQLState() string }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23503" {
			return uuid.Nil, fmt.Errorf("%w: organization %v", service.ErrNotFound, org)
		}
		return uuid.Nil, fmt.Errorf("failed to add the grant: %w", err)
	}
	return id, audit.Record(ctx, tx, audit.Entry{Action: "grant.created", OrgID: &org, ObjectType: "entitlement_grant", ObjectID: id.String(),
		Changes: audit.Fields(map[string]any{"feature": f.Column, "delta": in.Delta, "flag": in.Flag, "validUntil": in.ValidUntil, "note": note})})
}

// EndGrant ends a superadmin grant now. Referral grants are managed through their referral (revoke it).
func EndGrant(ctx context.Context, org, id uuid.UUID) error {
	return withTx(ctx, func(tx pgx.Tx) error {
		var kind, status string
		err := tx.QueryRow(ctx, "SELECT source_kind, status FROM entitlement_grant WHERE id = $1 AND org_id = $2 FOR UPDATE", id, org).Scan(&kind, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: grant %v", service.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		if kind != "superadmin" {
			return fmt.Errorf("%w: a referral grant ends with its referral (revoke the referral instead)", service.ErrConflict)
		}
		if status != "active" {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE entitlement_grant SET status = 'ended', updated_at = now() WHERE id = $1", id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Action: "grant.ended", OrgID: &org, ObjectType: "entitlement_grant", ObjectID: id.String()})
	})
}

// --- notices to referrers -------------------------------------------------------------------------------

var appMailer = sync.OnceValue(mailer.FromEnv)

// noticeText is the referrer email per notice. Never the invitee's payment details.
func noticeText(notice string, r *Referral) (subject, body string) {
	who := "Your friend"
	if r.Source == "invite" && r.Invitee != "" {
		who = r.Invitee
	}
	bonus := []string{}
	for f, d := range r.Bonus {
		bonus = append(bonus, fmt.Sprintf("+%d %s", d, f))
	}
	switch notice {
	case "signed_up":
		return "Your friend joined lnk.by", who + " signed up for lnk.by. When they subscribe to a paid plan, you get a Referral bonus."
	case "on_hold":
		when := ""
		if r.HoldUntil != nil {
			when = " on " + r.HoldUntil.UTC().Format("2006-01-02")
		}
		return "Your Referral bonus is on its way", who + " subscribed to lnk.by. Your Referral bonus starts" + when + " and lasts while they keep paying."
	case "active":
		return "Your Referral bonus is active", "Your Referral bonus is active: " + strings.Join(bonus, ", ") + ". It follows what your friend pays and lasts while they keep paying."
	case "waiting":
		return "Your Referral bonus is waiting for a free slot", "Your friend pays, but every slot of your Referral bonus is taken. It starts as soon as one frees up."
	case "suspended":
		return "Your Referral bonus is paused", "Your friend's paid plan ended, so this Referral bonus is paused. It comes back if they subscribe again."
	case "revoked", "ended":
		return "Your Referral bonus ended", "One of your Referral bonuses ended."
	case "not_eligible":
		return "Your referral doesn't qualify", "A referral of yours doesn't qualify for a Referral bonus. See the Referral bonus page for details."
	}
	return "", ""
}

// FlushNotices emails referrers the notices queued by status changes (best effort; a failure keeps the
// notice for the next run). Called after the changes commit and by the periodic job.
func FlushNotices(ctx context.Context) {
	conn, err := db.Get(ctx)
	if err != nil {
		return
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT r.id, r.pending_notice, COALESCE(c.email, '') FROM referral r LEFT JOIN customer c ON c.id = r.referrer_id WHERE r.pending_notice IS NOT NULL LIMIT 200")
	if err != nil {
		return
	}
	type item struct {
		id            uuid.UUID
		notice, email string
	}
	items := []item{}
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.notice, &it.email) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	for _, it := range items {
		sent := it.email == ""
		if !sent {
			if r, err := Get(ctx, it.id); err == nil {
				if subject, body := noticeText(it.notice, r); subject != "" {
					if err := appMailer().Send(ctx, it.email, subject, body+"\n\nlnk.by", "<p>"+html.EscapeString(body)+"</p><p>lnk.by</p>"); err != nil {
						slog.Warn("referral notice not sent", "referral", it.id, "error", err)
						continue
					}
				}
				sent = true
			}
		}
		if sent {
			_, _ = conn.Exec(ctx, "UPDATE referral SET pending_notice = NULL WHERE id = $1 AND pending_notice = $2", it.id, it.notice)
		}
	}
}
