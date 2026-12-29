package referral

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service/audit"
)

// ResyncResult is what Resync did: how many organizations it looked at, how many of them got different
// grants, how many failed (their transaction rolled back; the rest went on).
type ResyncResult struct {
	Organizations int `json:"organizations"`
	Changed       int `json:"changed"`
	Failed        int `json:"failed"`
}

// resyncOrgsSQL: every organization a formula change can affect — it holds referral grants (active or
// suspended), or earns through a live referral (on hold, active, waiting).
const resyncOrgsSQL = `SELECT org_id FROM entitlement_grant
	WHERE source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest') AND status IN ('active', 'suspended')
	UNION
	SELECT bonus_org_id FROM referral WHERE bonus_org_id IS NOT NULL AND status = ANY($1)
	ORDER BY 1`

// Resync applies the current formula to every organization at once, instead of at each organization's next
// referral event: the rate-based bonus of every active referral is recomputed from its current payment
// (the same recompute a renewal does), then milestones, per-referral steps and the step bonus, and waiting
// referrals take slots a higher referral cap freed. Each organization runs in its own transaction, so one
// failure doesn't stop the rest. Running it twice changes nothing the second time.
func Resync(ctx context.Context, now time.Time) (ResyncResult, error) {
	res := ResyncResult{}
	conn, err := db.Get(ctx)
	if err != nil {
		return res, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, resyncOrgsSQL, liveStatuses)
	if err != nil {
		return res, fmt.Errorf("failed to list the organizations: %w", err)
	}
	orgs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return res, fmt.Errorf("failed to list the organizations: %w", err)
	}
	res.Organizations = len(orgs)
	for _, org := range orgs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		changed, err := resyncOrg(ctx, conn, org, now)
		switch {
		case err != nil:
			res.Failed++
			slog.Error("referral: failed to re-sync an organization", "org", org, "error", err)
		case changed:
			res.Changed++
		}
	}
	if err := audit.Record(ctx, conn, audit.Entry{Action: "referral.resync", ObjectType: "referral_config", ObjectID: "default",
		Changes: audit.Fields(map[string]any{"organizations": res.Organizations, "changed": res.Changed, "failed": res.Failed})}); err != nil {
		return res, err
	}
	FlushNotices(ctx)
	return res, nil
}

// resyncOrg re-syncs one organization in its own transaction; changed = its referral grants differ after.
func resyncOrg(ctx context.Context, conn *pgxpool.Conn, org uuid.UUID, now time.Time) (bool, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// serialize with activation / slot counting of this organization
	if _, err := tx.Exec(ctx, "SELECT 1 FROM organization WHERE id = $1 FOR UPDATE", org); err != nil {
		return false, err
	}
	c, err := loadConfig(ctx, tx)
	if err != nil {
		return false, err
	}
	before, err := grantSnapshot(ctx, tx, org)
	if err != nil {
		return false, err
	}
	rows, err := tx.Query(ctx, "SELECT id FROM referral WHERE bonus_org_id = $1 AND status = 'active' ORDER BY activated_at, id FOR UPDATE", org)
	if err != nil {
		return false, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		r, err := loadReferral(ctx, tx, id, true)
		if err != nil {
			return false, err
		}
		if err := recomputeFromPayment(ctx, tx, r, c); err != nil {
			return false, fmt.Errorf("referral %s: %w", r.ID, err)
		}
	}
	if err := syncOrgBonus(ctx, tx, org, c); err != nil {
		return false, err
	}
	if err := fillSlots(ctx, tx, org, c, now); err != nil {
		return false, err
	}
	after, err := grantSnapshot(ctx, tx, org)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return before != after, nil
}

// recomputeFromPayment is the renewal recompute for an active referral: its bonus from the paying
// organization's live subscription price (less refunds), or — when that subscription is gone and the
// referral wasn't paused yet — from the amount it last counted.
func recomputeFromPayment(ctx context.Context, tx pgx.Tx, r *Referral, c Config) error {
	q, live, err := payingQuote(ctx, tx, r)
	if err != nil {
		return err
	}
	var currency string
	var monthly int64
	switch {
	case live:
		if monthly, err = countedMonthly(ctx, tx, *r.PayingOrgID, q); err != nil {
			return err
		}
		currency = q.Currency
		if r.Currency == nil || *r.Currency != currency || r.CountedMinor == nil || *r.CountedMinor != monthly {
			if _, err := tx.Exec(ctx, "UPDATE referral SET currency = $2, counted_minor = $3, updated_at = now() WHERE id = $1", r.ID, currency, monthly); err != nil {
				return err
			}
		}
	case r.Currency != nil && r.CountedMinor != nil:
		currency, monthly = *r.Currency, *r.CountedMinor
	default:
		return nil // nothing to compute from
	}
	return applyDeltas(ctx, tx, r, c, c.Deltas(currency, monthly), "referral.recomputed")
}

// grantSnapshot is a canonical text form of an organization's referral grants (to tell whether they changed).
func grantSnapshot(ctx context.Context, tx pgx.Tx, org uuid.UUID) (string, error) {
	rows, err := tx.Query(ctx, `SELECT source_kind, COALESCE(source_id::text, ''), feature, COALESCE(delta, 0), COALESCE(flag, false), status
		FROM entitlement_grant WHERE org_id = $1 AND source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest')
		ORDER BY source_kind, source_id, feature`, org)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var kind, src, feature, status string
		var delta int64
		var flag bool
		if err := rows.Scan(&kind, &src, &feature, &delta, &flag, &status); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s|%s|%s|%d|%t|%s\n", kind, src, feature, delta, flag, status)
	}
	return b.String(), rows.Err()
}
