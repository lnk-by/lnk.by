package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/notify"
	"github.com/lnk.by/shared/service/usage"
)

// HighUsagePct: a meter at this share of its limit (and below 100 %) raises usage.high.
const HighUsagePct = 80

// meterNouns name what each usage meter counts, for the English text (the web translates from params).
var meterNouns = map[string]string{
	"maxShortURLs":                 "Short links",
	"maxCampaigns":                 "Campaigns",
	"maxLandingPages":              "Landing pages",
	"maxRouters":                   "Smart routes",
	"maxApiTokens":                 "API tokens",
	"maxSeats":                     "Members",
	"maxNotificationSubscriptions": "Notifications",
	"maxBrandProtections":          "Brand protections",
	"storageMb":                    "Storage (MB)",
}

// usageAlerts reports every organization's meters at 80–99 % (usage.high) and at 100 % (usage.full),
// from the same counts as GET /organizations/:id/usage. Unlimited meters and limits of 0 (the feature
// isn't on the plan) never alert.
//
// One usage.ForOrg per organization (two queries each): fine at today's scale; a single grouped query
// per meter would be the next step at many thousands of organizations.
func usageAlerts(ctx context.Context, _ time.Time, org *uuid.UUID) ([]notify.Alert, error) {
	orgs, err := activeOrgs(ctx, org)
	if err != nil {
		return nil, err
	}
	var out []notify.Alert
	for _, id := range orgs {
		u, err := usage.ForOrg(ctx, id, nil)
		if err != nil {
			return nil, fmt.Errorf("usage of %s: %w", id, err)
		}
		for _, field := range usage.Fields() {
			m, ok := u.Meters[field]
			if !ok || entitlement.Unlimited(m.Limit) || m.Limit <= 0 {
				continue
			}
			pct := int(m.Used * 100 / int64(m.Limit))
			noun := meterNouns[field]
			if noun == "" {
				noun = field
			}
			params := map[string]any{"meter": field, "used": m.Used, "limit": m.Limit, "pct": min(pct, 100)}
			a := notify.Alert{OrgID: id, Subject: field, Audience: notify.AudienceAdmins, Link: "/plan", Params: params,
				Title: fmt.Sprintf("%s: %d of %d used", noun, m.Used, m.Limit)}
			switch {
			case pct >= 100:
				a.Key, a.Severity = KeyUsageFull, notify.SeverityProblem
				a.Body = "The limit is reached: creating more is refused until the plan grows."
			case pct >= HighUsagePct:
				a.Key, a.Severity = KeyUsageHigh, notify.SeverityWarning
				a.Body = fmt.Sprintf("%d%% of your plan's limit is used.", pct)
			default:
				continue
			}
			out = append(out, a)
		}
	}
	return out, nil
}
