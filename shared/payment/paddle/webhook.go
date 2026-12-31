package paddle

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
)

// Webhooks (https://developer.paddle.com/webhooks/signature-verification): the Paddle-Signature header is
// "ts=<unix>;h1=<hex>" (more than one h1 while a secret is rotated); h1 is HMAC-SHA256 of "<ts>:<raw body>"
// keyed with the notification destination's secret.

var errSignature = errors.New("paddle: invalid webhook signature")

// verify checks the signature of body and the age of its timestamp.
func (p *Paddle) verify(header string, body []byte) error {
	var ts string
	var sigs []string
	for _, part := range strings.Split(header, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "ts":
			ts = v
		case "h1":
			sigs = append(sigs, v)
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return errSignature
	}
	if age := p.now().Sub(time.Unix(unix, 0)); age > WebhookTolerance || age < -WebhookTolerance {
		return fmt.Errorf("paddle: stale webhook timestamp")
	}
	mac := hmac.New(sha256.New, []byte(p.webhookSecret))
	mac.Write([]byte(ts + ":"))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, s := range sigs {
		if got, err := hex.DecodeString(s); err == nil && hmac.Equal(got, want) {
			return nil
		}
	}
	return errSignature
}

// notification is the webhook envelope (https://developer.paddle.com/webhooks/transactions/transaction-completed).
type notification struct {
	EventID   string          `json:"event_id"`
	EventType string          `json:"event_type"`
	Data      json.RawMessage `json:"data"`
}

type transaction struct {
	ID             string            `json:"id"`
	Status         string            `json:"status"`
	Origin         string            `json:"origin"`
	SubscriptionID string            `json:"subscription_id"`
	CustomData     map[string]string `json:"custom_data"`
	Items          []struct {
		Price struct {
			CustomData map[string]string `json:"custom_data"`
		} `json:"price"`
	} `json:"items"`
	Payments []struct {
		ErrorCode string `json:"error_code"`
	} `json:"payments"`
}

// ours returns our payment id and kind from a transaction: the item's price custom_data (set on every
// price we create), else — only for a transaction not made by a subscription, whose custom_data could be
// copied from the subscription — the transaction's own.
func (t transaction) ours() (uuid.UUID, string, bool) {
	if t.Origin == "subscription_recurring" {
		// Paddle's own renewal: its item is the checkout's recurring price, whose custom_data names the
		// first payment — not this one
		return uuid.Nil, "", false
	}
	for _, it := range t.Items {
		if id, err := uuid.FromString(it.Price.CustomData[keyPayment]); err == nil {
			return id, it.Price.CustomData[keyKind], true
		}
	}
	if !strings.HasPrefix(t.Origin, "subscription") {
		if id, err := uuid.FromString(t.CustomData[keyPayment]); err == nil {
			return id, t.CustomData[keyKind], true
		}
	}
	return uuid.Nil, "", false
}

var refundTagRe = regexp.MustCompile(`\[lnk\.by refund ([0-9a-fA-F-]{36})\]`)

// ParseWebhook verifies a notification and translates it. Handled events (subscribe the notification
// destination to these): transaction.completed, transaction.payment_failed, subscription.created,
// adjustment.updated. Everything else — and events about objects lnk.by did not create — is
// payment.ErrIgnored, answered 200.
func (p *Paddle) ParseWebhook(r *http.Request) (payment.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return payment.Event{}, fmt.Errorf("paddle: reading the webhook: %w", err)
	}
	if err := p.verify(r.Header.Get("Paddle-Signature"), body); err != nil {
		return payment.Event{}, err
	}
	var n notification
	if err := json.Unmarshal(body, &n); err != nil {
		return payment.Event{}, fmt.Errorf("paddle: decoding the webhook: %w", err)
	}
	ignored := func(why string) (payment.Event, error) {
		return payment.Event{}, fmt.Errorf("%w: paddle %s %s: %s", payment.ErrIgnored, n.EventType, n.EventID, why)
	}
	switch n.EventType {
	case "transaction.completed", "transaction.payment_failed":
		var t transaction
		if err := json.Unmarshal(n.Data, &t); err != nil {
			return payment.Event{}, fmt.Errorf("paddle: decoding the transaction: %w", err)
		}
		id, kind, ok := t.ours()
		if !ok {
			if t.Origin == "subscription_recurring" && n.EventType == "transaction.completed" {
				// Paddle billed a subscription on its own schedule: SyncSchedule failed or was late
				slog.Warn("paddle: a subscription renewed on Paddle's own schedule; nothing was applied — refund it in Paddle if it duplicates a lnk.by renewal",
					"transaction", t.ID, "subscription", t.SubscriptionID)
			}
			return ignored("not a lnk.by payment")
		}
		failed := n.EventType == "transaction.payment_failed"
		if kind == kindCheck {
			if failed {
				return ignored("the customer can retry in the checkout")
			}
			if t.SubscriptionID == "" {
				// TODO(sandbox): confirm subscription_id is set on transaction.completed of a checkout;
				// otherwise subscription.created (handled below) completes the checkout.
				return ignored("no subscription yet; waiting for subscription.created")
			}
			return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: id, ProviderRef: t.SubscriptionID, PaymentRef: t.ID}, nil
		}
		if failed {
			msg := "payment failed"
			if len(t.Payments) > 0 && t.Payments[len(t.Payments)-1].ErrorCode != "" {
				msg = "payment failed: " + t.Payments[len(t.Payments)-1].ErrorCode
			}
			return payment.Event{Type: payment.PaymentFailed, PaymentID: id, ProviderRef: t.ID, Message: msg}, nil
		}
		return payment.Event{Type: payment.PaymentSucceeded, PaymentID: id, ProviderRef: t.ID}, nil

	case "subscription.created":
		// TODO(sandbox): confirm the subscription's custom_data is copied from the checkout transaction.
		var s struct {
			ID            string            `json:"id"`
			TransactionID string            `json:"transaction_id"`
			CustomData    map[string]string `json:"custom_data"`
		}
		if err := json.Unmarshal(n.Data, &s); err != nil {
			return payment.Event{}, fmt.Errorf("paddle: decoding the subscription: %w", err)
		}
		id, err := uuid.FromString(s.CustomData[keyPayment])
		if err != nil || s.CustomData[keyKind] != kindCheck {
			return ignored("not a lnk.by checkout")
		}
		return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: id, ProviderRef: s.ID, PaymentRef: s.TransactionID}, nil

	case "adjustment.updated":
		var a adjustment
		if err := json.Unmarshal(n.Data, &a); err != nil {
			return payment.Event{}, fmt.Errorf("paddle: decoding the adjustment: %w", err)
		}
		m := refundTagRe.FindStringSubmatch(a.Reason)
		if a.Action != "refund" || m == nil {
			return ignored("not a lnk.by refund")
		}
		if a.Status != "rejected" && a.Status != "reversed" {
			return ignored("refund " + a.Status)
		}
		id, err := uuid.FromString(m[1])
		if err != nil {
			return ignored("not a lnk.by refund")
		}
		return payment.Event{Type: payment.RefundFailed, PaymentID: id, PaymentRef: a.ID, Message: "Paddle " + a.Status + " the refund"}, nil
	}
	return ignored("event type not used")
}
