package httpapi

// The superadmin billing manager (docs/BILLING.md, "Billing manager (superadmin)"): GET /admin/payments
// (JSON page + per-currency summary), GET /admin/payments.csv (the same filter, every row) and
// POST /admin/payments/:id/refunds (docs/BILLING.md, "Refunds").

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/billing"
)

func optInt64(c *gin.Context, name string) (*int64, error) {
	v := strings.TrimSpace(c.Query(name))
	if v == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be an integer (minor units)", service.ErrValidation, name)
	}
	return &n, nil
}

// paymentQuery reads the filter and sort: from/to (date or RFC 3339; "to" dates are inclusive), org (an
// organization id, or a name to search), user (email or name), status, kind, provider, currency, plan,
// minAmount/maxAmount (minor units), refundOf (a payment id: its refunds), sort=date|amount and
// order=asc|desc.
func paymentQuery(c *gin.Context) (billing.PaymentFilter, billing.PaymentSort, error) {
	f := billing.PaymentFilter{
		User: c.Query("user"), Status: c.Query("status"), Kind: c.Query("kind"),
		Provider: strings.TrimSpace(c.Query("provider")), Currency: strings.TrimSpace(c.Query("currency")),
	}
	s := billing.PaymentSort{Column: c.Query("sort"), Asc: c.Query("order") == "asc"}
	var err error
	if f.From, err = parseTime(c.Query("from"), false); err != nil {
		return f, s, err
	}
	if f.To, err = parseTime(c.Query("to"), true); err != nil {
		return f, s, err
	}
	if org := strings.TrimSpace(c.Query("org")); org != "" {
		if id, err := uuid.FromString(org); err == nil {
			f.OrgID = &id
		} else {
			f.Org = org
		}
	}
	if v := strings.TrimSpace(c.Query("plan")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, s, fmt.Errorf("%w: plan must be a plan number", service.ErrValidation)
		}
		f.Plan = &n
	}
	if v := strings.TrimSpace(c.Query("refundOf")); v != "" {
		id, err := uuid.FromString(v)
		if err != nil {
			return f, s, fmt.Errorf("%w: refundOf must be a payment id", service.ErrValidation)
		}
		f.RefundOf = &id
	}
	if f.MinAmount, err = optInt64(c, "minAmount"); err != nil {
		return f, s, err
	}
	if f.MaxAmount, err = optInt64(c, "maxAmount"); err != nil {
		return f, s, err
	}
	return f, s, billing.ValidatePaymentQuery(f, s)
}

func adminPayments(c *gin.Context) {
	f, s, err := paymentQuery(c)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))
	page, err := billing.QueryPayments(c.Request.Context(), f, s, limit, offset)
	respond(c, http.StatusOK, page, err)
}

var paymentCSVColumns = []string{"date", "amount", "currency", "amount_minor", "kind", "status", "message", "plan", "plan_name",
	"period", "provider", "provider_ref", "organization_id", "organization", "user_id", "user_email", "user_name", "subscription_id", "payment_id",
	"refund_of", "refund_reason", "refunded_minor"}

// adminPaymentsCSV streams the filtered payments as CSV (UTF-8 with a BOM, like the stats export), and
// records the export in the audit log.
func adminPaymentsCSV(c *gin.Context) {
	f, s, err := paymentQuery(c)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, err)
		return
	}
	attachment(c, "text/csv; charset=utf-8", "lnkby-payments_"+time.Now().UTC().Format("20060102-150405")+".csv")
	_, _ = c.Writer.WriteString(utf8BOM)
	w := csv.NewWriter(c.Writer)
	_ = w.Write(paymentCSVColumns)
	rows := 0
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	err = billing.StreamPayments(c.Request.Context(), f, s, func(p billing.AdminPayment) error {
		rec := []string{
			p.CreatedAt.UTC().Format(time.RFC3339), p.Amount, p.Currency, strconv.FormatInt(p.AmountMinor, 10), p.Kind, p.Status,
			csvSafe(str(p.Message)), strconv.Itoa(p.Plan), csvSafe(p.PlanName), string(p.Period), p.Provider, csvSafe(str(p.ProviderRef)),
			p.Org.ID.String(), csvSafe(p.Org.Name), "", "", "", "", p.ID.String(),
			"", csvSafe(str(p.Reason)), strconv.FormatInt(p.RefundedMinor, 10),
		}
		if p.RefundOf != nil {
			rec[19] = p.RefundOf.String()
		}
		if p.User != nil {
			rec[14], rec[15], rec[16] = p.User.ID.String(), csvSafe(p.User.Email), csvSafe(p.User.Name)
		}
		if p.Subscription != nil {
			rec[17] = p.Subscription.String()
		}
		rows++
		if err := w.Write(rec); err != nil {
			return err
		}
		if rows%500 == 0 {
			w.Flush()
			c.Writer.Flush()
		}
		return w.Error()
	})
	w.Flush()
	if err == nil {
		err = w.Error()
	}
	if err != nil {
		// the status line is sent; the client gets a truncated file
		slog.Warn("payments export interrupted", "error", err)
		return
	}
	audit.Log(context.WithoutCancel(c.Request.Context()), audit.Entry{
		Action: "billing.payments_exported", ObjectType: "payment", OrgID: f.OrgID,
		Changes: audit.Fields(map[string]any{"rows": rows, "filter": c.Request.URL.RawQuery}),
	})
}

// adminRefund refunds (part of) a payment: {amount (minor units; omitted = everything left), reason,
// cancel, idempotencyKey (or the Idempotency-Key header)}. 400 for a bad amount or a payment that can't be
// refunded; 402 when the provider refuses (the failed refund row is kept).
func adminRefund(c *gin.Context, id uuid.UUID) {
	var body struct {
		Amount         *int64 `json:"amount"`
		Reason         string `json:"reason"`
		Cancel         bool   `json:"cancel"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: a JSON body {amount, reason, cancel} is required", service.ErrValidation))
		return
	}
	key := body.IdempotencyKey
	if key == "" {
		key = c.GetHeader("Idempotency-Key")
	}
	res, err := billing.Refund(c.Request.Context(), billing.RefundInput{
		PaymentID: id, AmountMinor: body.Amount, Reason: body.Reason, Cancel: body.Cancel, Key: key, By: principalOf(c).ID,
	})
	if errors.Is(err, billing.ErrRefundFailed) {
		abort(c, http.StatusPaymentRequired, err.Error())
		return
	}
	respond(c, http.StatusOK, res, err)
}
