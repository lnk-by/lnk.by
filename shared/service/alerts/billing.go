package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/notify"
)

// billingAlerts reports a past-due subscription, a subscription set to end at a period end within Soon,
// and the last paid period of a fixed term ending within Soon (docs/BILLING.md).
func billingAlerts(ctx context.Context, now time.Time, orgScope *uuid.UUID) ([]notify.Alert, error) {
	var out []notify.Alert
	err := query(ctx, `SELECT s.org_id, s.status, s.cancel_at_end, s.period_end, s.next_retry_at,
			s.term_periods IS NOT NULL AND s.periods_billed >= s.term_periods
		FROM subscription s JOIN organization o ON o.id = s.org_id AND o.status = 'active'
		WHERE s.status IN ('trialing', 'active', 'past_due') AND ($1::uuid IS NULL OR s.org_id = $1) ORDER BY s.org_id`, []any{orgScope}, func(r pgx.Rows) error {
		var org uuid.UUID
		var status string
		var cancelAtEnd, lastTermPeriod bool
		var periodEnd time.Time
		var nextRetry *time.Time
		if err := r.Scan(&org, &status, &cancelAtEnd, &periodEnd, &nextRetry, &lastTermPeriod); err != nil {
			return err
		}
		alert := func(key, severity, title, body string, params map[string]any) {
			out = append(out, notify.Alert{OrgID: org, Key: key, Severity: severity, Audience: notify.AudienceAdmins,
				Title: title, Body: body, Link: "/plan", Params: params})
		}
		endsSoon := periodEnd.After(now) && !periodEnd.After(now.Add(Soon))
		d := days(now, periodEnd)
		switch {
		case status == "past_due":
			body := "The last payment failed. Update the payment method to keep your plan."
			params := map[string]any{}
			if nextRetry != nil {
				body = fmt.Sprintf("The last payment failed; it is tried again on %s. Update the payment method to keep your plan.", nextRetry.UTC().Format("2006-01-02"))
				params["retry"] = nextRetry.UTC().Format("2006-01-02")
			}
			alert(KeyPastDue, notify.SeverityProblem, "Payment failed: your subscription is past due", body, params)
		case cancelAtEnd && endsSoon:
			alert(KeyCancelAtEnd, notify.SeverityWarning, fmt.Sprintf("Your subscription ends %s", inDays(d)),
				"It was cancelled at the period end; the organization then moves to the Free plan. Resume it to keep your plan.",
				map[string]any{"days": d, "date": periodEnd.UTC().Format("2006-01-02")})
		case lastTermPeriod && endsSoon:
			alert(KeyTermEnding, notify.SeverityInfo, fmt.Sprintf("Your fixed-term plan ends %s", inDays(d)),
				"The last paid period of the term is running. Choose how to continue on the Plan page.",
				map[string]any{"days": d, "date": periodEnd.UTC().Format("2006-01-02")})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	return out, nil
}
