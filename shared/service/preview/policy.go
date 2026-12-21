package preview

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
)

// Automatic refresh policy (docs/LINK_PREVIEW.md, "Automatic refresh"): the platform default
// (PREVIEW_REFRESH_DEFAULT_DAYS), the organization's choice (organization.preview_refresh_days) and the
// plan's fastest allowed rate (entitlement preview_refresh_min_days). Off (0) at the platform or the
// organization wins; otherwise the interval is the chosen days, never faster than the plan allows.
const (
	DefaultRefreshDays = 7   // the platform default when PREVIEW_REFRESH_DEFAULT_DAYS is unset
	MaxRefreshDays     = 365 // the longest interval an organization may choose
	day                = 24 * time.Hour
	maxBackoff         = 90 * day // a failing link is retried at least this often
)

// PlatformRefreshDays is the platform default interval in days: PREVIEW_REFRESH_DEFAULT_DAYS (0 = off),
// DefaultRefreshDays when unset or invalid.
func PlatformRefreshDays() int {
	v := strings.TrimSpace(os.Getenv("PREVIEW_REFRESH_DEFAULT_DAYS"))
	if v == "" {
		return DefaultRefreshDays
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > MaxRefreshDays {
		slog.Warn("invalid PREVIEW_REFRESH_DEFAULT_DAYS; using the default", "value", v, "default", DefaultRefreshDays)
		return DefaultRefreshDays
	}
	return n
}

// EffectiveDays combines the levels: the organization's days (nil = the platform's), 0 = off, else never
// below the plan's minimum.
func EffectiveDays(orgDays *int, platformDays, planMinDays int) int {
	d := platformDays
	if orgDays != nil {
		d = *orgDays
	}
	if d <= 0 {
		return 0
	}
	return max(d, planMinDays, 1)
}

// unchangedInterval is the wait after a refresh that found nothing new: it doubles per unchanged run,
// up to 4× the base, so a static page is checked less often.
func unchangedInterval(base time.Duration, unchangedRuns int) time.Duration {
	return base << min(max(unchangedRuns, 0), 2)
}

// failureInterval is the wait after a failed refresh: base × 2^failedRuns, capped at maxBackoff.
func failureInterval(base time.Duration, failedRuns int) time.Duration {
	d := base
	for i := 0; i < failedRuns && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

// Policy is an organization's automatic-refresh setting with what it resolves to.
type Policy struct {
	RefreshDays   *int `json:"refreshDays"`         // the organization's choice: null = platform default, 0 = off, else days
	PlatformDays  int  `json:"platformDefaultDays"` // the platform default (0 = off)
	PlanMinDays   int  `json:"planMinDays"`         // the plan's fastest allowed interval
	EffectiveDays int  `json:"effectiveDays"`       // what applies: 0 = off
}

// planMinDays is the plan minimum of an organization (nil: a link without one → the platform floor).
func planMinDays(ctx context.Context, orgID *uuid.UUID) int {
	var e entitlement.Entitlements
	var err error
	if orgID != nil {
		e, err = entitlement.ForOrg(ctx, *orgID)
	}
	if orgID == nil || err != nil {
		e, err = entitlement.Floor(ctx)
	}
	if err != nil || e.PreviewRefreshMinDays < 1 {
		return entitlement.DefaultPreviewRefreshMinDays
	}
	return e.PreviewRefreshMinDays
}

// PolicyFor loads an organization's policy (nil = links without an organization).
func PolicyFor(ctx context.Context, orgID *uuid.UUID) (Policy, error) {
	p := Policy{PlatformDays: PlatformRefreshDays(), PlanMinDays: planMinDays(ctx, orgID)}
	if orgID != nil {
		conn, err := db.Get(ctx)
		if err != nil {
			return Policy{}, err
		}
		var days *int16
		err = conn.QueryRow(ctx, `SELECT preview_refresh_days FROM organization WHERE id = $1`, *orgID).Scan(&days)
		conn.Release()
		if errors.Is(err, pgx.ErrNoRows) {
			return Policy{}, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
		}
		if err != nil {
			return Policy{}, err
		}
		if days != nil {
			d := int(*days)
			p.RefreshDays = &d
		}
	}
	p.EffectiveDays = EffectiveDays(p.RefreshDays, p.PlatformDays, p.PlanMinDays)
	return p, nil
}

// SetOrgRefreshDays stores an organization's choice: nil = the platform default, 0 = off, else 1..365
// days and not faster than its plan allows. Links already scheduled further out than the new interval
// are pulled in, so a faster choice applies without waiting out the old one.
func SetOrgRefreshDays(ctx context.Context, orgID uuid.UUID, days *int) (Policy, error) {
	if days != nil {
		switch d := *days; {
		case d < 0:
			return Policy{}, fmt.Errorf("%w: refreshDays must be 0 (off) or a number of days", service.ErrValidation)
		case d > MaxRefreshDays:
			return Policy{}, fmt.Errorf("%w: refreshDays must be at most %d", service.ErrValidation, MaxRefreshDays)
		case d > 0:
			if planMin := planMinDays(ctx, &orgID); d < planMin {
				return Policy{}, fmt.Errorf("%w: your plan allows automatic preview refresh at most every %d days", service.ErrValidation, planMin)
			}
		}
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return Policy{}, err
	}
	tag, err := conn.Exec(ctx, `UPDATE organization SET preview_refresh_days = $2, updated_at = now() WHERE id = $1`, orgID, days)
	conn.Release()
	if err != nil {
		return Policy{}, err
	}
	if tag.RowsAffected() == 0 {
		return Policy{}, fmt.Errorf("%w: organization %v", service.ErrNotFound, orgID)
	}
	p, err := PolicyFor(ctx, &orgID)
	if err != nil {
		return Policy{}, err
	}
	if p.EffectiveDays > 0 {
		conn, err := db.Get(ctx)
		if err != nil {
			return p, err
		}
		defer conn.Release()
		_, err = conn.Exec(ctx, `UPDATE link_preview lp SET next_refresh_at = now() + make_interval(days => $2)
			FROM shorturl s WHERE s.key = lp.key AND s.organization_id = $1
			  AND lp.next_refresh_at > now() + make_interval(days => $2)`, orgID, p.EffectiveDays)
		return p, err
	}
	return p, nil
}

// baseIntervalFor is the base refresh interval of a link's organization (0 = off).
func baseIntervalFor(ctx context.Context, key string) time.Duration {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0
	}
	var orgID *uuid.UUID
	var orgDays *int16
	err = conn.QueryRow(ctx, `SELECT s.organization_id, o.preview_refresh_days FROM shorturl s
		LEFT JOIN organization o ON o.id = s.organization_id WHERE s.key = $1`, key).Scan(&orgID, &orgDays)
	conn.Release()
	if err != nil {
		return 0
	}
	var days *int
	if orgDays != nil {
		d := int(*orgDays)
		days = &d
	}
	return time.Duration(EffectiveDays(days, PlatformRefreshDays(), planMinDays(ctx, orgID))) * day
}
