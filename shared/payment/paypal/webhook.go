package paypal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/payment"
)

// maxWebhookBody bounds a notification body.
const maxWebhookBody = 1 << 20

// webhookEvent is the envelope of a PayPal notification.
// https://developer.paypal.com/api/rest/webhooks/
type webhookEvent struct {
	ID           string          `json:"id"`
	EventType    string          `json:"event_type"`
	ResourceType string          `json:"resource_type"`
	Resource     json.RawMessage `json:"resource"`
}

// ParseWebhook verifies a PayPal notification with PayPal's verify-webhook-signature API and translates
// it into an Event. It may call PayPal: CHECKOUT.ORDER.APPROVED is where the approved checkout order is
// captured. The request body stays readable afterwards.
//
// Events (https://developer.paypal.com/api/rest/webhooks/event-names/):
//   - CHECKOUT.ORDER.APPROVED (our checkout order): capture it → checkout.succeeded with the saved vault
//     id and the capture id, checkout.failed when PayPal declines, ErrIgnored while the capture is pending.
//   - PAYMENT.CAPTURE.COMPLETED: a checkout capture → checkout.succeeded (the vault id read from the
//     order; covers a capture that was pending and the case where the APPROVED delivery was lost), a
//     renewal/upgrade capture → payment.succeeded.
//   - PAYMENT.CAPTURE.DECLINED / DENIED → checkout.failed or payment.failed.
//   - PAYMENT.CAPTURE.REFUNDED (a refund made by lnk.by) → refund.succeeded with our refund id.
//   - anything else, PAYMENT.CAPTURE.PENDING, and payments not made by lnk.by → ErrIgnored.
//
// The same outcome may arrive twice (APPROVED and CAPTURE.COMPLETED, PayPal redeliveries); billing
// ignores events for payments that are no longer pending.
func (p *Provider) ParseWebhook(r *http.Request) (payment.Event, error) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil {
		return payment.Event{}, fmt.Errorf("paypal: failed to read the notification: %w", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if len(raw) > maxWebhookBody {
		return payment.Event{}, errors.New("paypal: notification too large")
	}
	var ev webhookEvent
	if err := json.Unmarshal(raw, &ev); err != nil || ev.EventType == "" {
		return payment.Event{}, errors.New("paypal: not a PayPal notification")
	}
	if err := p.verify(r.Context(), r.Header, raw); err != nil {
		return payment.Event{}, err
	}
	return p.translate(r.Context(), ev)
}

// verify asks PayPal whether the notification is genuine and meant for our webhook. The event is sent
// back byte for byte: re-encoding it (json.Marshal compacts and HTML-escapes even a json.RawMessage)
// could change it and fail the check.
// https://developer.paypal.com/docs/api/webhooks/v1/#verify-webhook-signature_post
func (p *Provider) verify(ctx context.Context, h http.Header, raw []byte) error {
	head := struct {
		AuthAlgo         string `json:"auth_algo"`
		CertURL          string `json:"cert_url"`
		TransmissionID   string `json:"transmission_id"`
		TransmissionSig  string `json:"transmission_sig"`
		TransmissionTime string `json:"transmission_time"`
		WebhookID        string `json:"webhook_id"`
	}{
		AuthAlgo:         h.Get("PAYPAL-AUTH-ALGO"),
		CertURL:          h.Get("PAYPAL-CERT-URL"),
		TransmissionID:   h.Get("PAYPAL-TRANSMISSION-ID"),
		TransmissionSig:  h.Get("PAYPAL-TRANSMISSION-SIG"),
		TransmissionTime: h.Get("PAYPAL-TRANSMISSION-TIME"),
		WebhookID:        p.cfg.WebhookID,
	}
	if head.AuthAlgo == "" || head.CertURL == "" || head.TransmissionID == "" || head.TransmissionSig == "" || head.TransmissionTime == "" {
		return errors.New("paypal: notification without PayPal signature headers")
	}
	b, err := json.Marshal(head)
	if err != nil {
		return err
	}
	// {...head fields..., "webhook_event": <raw>}
	body := make([]byte, 0, len(b)+len(raw)+20)
	body = append(body, b[:len(b)-1]...)
	body = append(body, `,"webhook_event":`...)
	body = append(body, raw...)
	body = append(body, '}')
	var res struct {
		VerificationStatus string `json:"verification_status"`
	}
	if err := p.do(ctx, http.MethodPost, "/v1/notifications/verify-webhook-signature", "", rawBody(body), &res); err != nil {
		return fmt.Errorf("paypal: failed to verify the notification: %w", err)
	}
	if res.VerificationStatus != "SUCCESS" {
		return errors.New("paypal: invalid notification signature")
	}
	return nil
}

func (p *Provider) translate(ctx context.Context, ev webhookEvent) (payment.Event, error) {
	switch ev.EventType {
	case "CHECKOUT.ORDER.APPROVED":
		var o order
		if err := json.Unmarshal(ev.Resource, &o); err != nil || o.ID == "" {
			return payment.Event{}, errors.New("paypal: CHECKOUT.ORDER.APPROVED without an order")
		}
		pid, ok := ourID(o.customID(), prefixCheckout)
		if !ok {
			return payment.Event{}, ignored(ev)
		}
		return p.captureCheckout(ctx, pid, o.ID)

	case "PAYMENT.CAPTURE.COMPLETED", "PAYMENT.CAPTURE.DECLINED", "PAYMENT.CAPTURE.DENIED":
		var c capture
		if err := json.Unmarshal(ev.Resource, &c); err != nil || c.ID == "" {
			return payment.Event{}, fmt.Errorf("paypal: %s without a capture", ev.EventType)
		}
		succeeded := ev.EventType == "PAYMENT.CAPTURE.COMPLETED"
		if pid, ok := ourID(c.CustomID, prefixCharge); ok {
			if succeeded {
				return payment.Event{Type: payment.PaymentSucceeded, PaymentID: pid, ProviderRef: c.ID}, nil
			}
			return payment.Event{Type: payment.PaymentFailed, PaymentID: pid, ProviderRef: c.ID, Message: failedMessage(&c)}, nil
		}
		if pid, ok := ourID(c.CustomID, prefixCheckout); ok {
			if !succeeded {
				return payment.Event{Type: payment.CheckoutFailed, PaymentID: pid, ProviderRef: c.ID, Message: failedMessage(&c)}, nil
			}
			// the subscription needs the saved vault id, which the capture doesn't carry: read the order
			// TODO(sandbox): confirm the webhook's capture carries supplementary_data.related_ids.order_id
			orderID := c.SupplementaryData.RelatedIDs.OrderID
			if orderID == "" {
				return payment.Event{}, errors.New("paypal: checkout capture without its order id")
			}
			var o order
			if err := p.do(ctx, http.MethodGet, "/v2/checkout/orders/"+url.PathEscape(orderID), "", nil, &o); err != nil {
				return payment.Event{}, fmt.Errorf("paypal: failed to read order %s: %w", orderID, err)
			}
			return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: ref{Vault: o.vaultID(), Capture: c.ID}.String()}, nil
		}
		return payment.Event{}, ignored(ev)

	case "PAYMENT.CAPTURE.REFUNDED":
		// the resource is the refund; custom_id is the one Refund set
		// TODO(sandbox): confirm the resource is the refund (not the capture) and carries our custom_id
		var rf refund
		if err := json.Unmarshal(ev.Resource, &rf); err != nil {
			return payment.Event{}, errors.New("paypal: PAYMENT.CAPTURE.REFUNDED without a refund")
		}
		rid, ok := ourID(rf.CustomID, prefixRefund)
		if !ok {
			// a refund made in PayPal's dashboard: lnk.by has no row for it (see docs/payments/PAYPAL.md)
			return payment.Event{}, ignored(ev)
		}
		return payment.Event{Type: payment.RefundSucceeded, PaymentID: rid, ProviderRef: rf.ID}, nil
	}
	return payment.Event{}, ignored(ev)
}

// captureCheckout captures an approved checkout order and reports the outcome. Capturing twice is
// harmless: the PayPal-Request-Id makes a retry return the first capture, and an order captured
// earlier (ORDER_ALREADY_CAPTURED) is read instead.
// https://developer.paypal.com/docs/api/orders/v2/#orders_capture
func (p *Provider) captureCheckout(ctx context.Context, pid uuid.UUID, orderID string) (payment.Event, error) {
	var o order
	path := "/v2/checkout/orders/" + url.PathEscape(orderID)
	err := p.do(ctx, http.MethodPost, path+"/capture", "capture-"+orderID, struct{}{}, &o)
	var ae *apiError
	if errors.As(err, &ae) && ae.has("ORDER_ALREADY_CAPTURED") {
		o = order{}
		err = p.do(ctx, http.MethodGet, path, "", nil, &o)
	} else if errors.As(err, &ae) && ae.business() {
		return payment.Event{Type: payment.CheckoutFailed, PaymentID: pid, Message: ae.safeMessage()}, nil
	}
	if err != nil {
		// an outage: the error makes PayPal redeliver the notification later
		return payment.Event{}, fmt.Errorf("paypal: failed to capture order %s: %w", orderID, err)
	}
	c := o.capture()
	if c == nil {
		return payment.Event{}, fmt.Errorf("paypal: order %s has no capture (status %s)", orderID, o.Status)
	}
	switch captureStatus(c.Status) {
	case payment.StatusSucceeded:
		return payment.Event{Type: payment.CheckoutSucceeded, PaymentID: pid, ProviderRef: ref{Vault: o.vaultID(), Capture: c.ID}.String()}, nil
	case payment.StatusPending:
		// reported by PAYMENT.CAPTURE.COMPLETED / DECLINED later
		return payment.Event{}, fmt.Errorf("%w: capture %s of order %s is pending (%s)", ErrIgnored, c.ID, orderID, c.StatusDetails.Reason)
	}
	return payment.Event{Type: payment.CheckoutFailed, PaymentID: pid, ProviderRef: ref{Capture: c.ID}.String(), Message: c.failureMessage()}, nil
}

func failedMessage(c *capture) string {
	if c.Status == "" {
		c.Status = "DECLINED"
	}
	if m := c.failureMessage(); m != "" {
		return m
	}
	return "PayPal declined the payment"
}

// ourID reads our id from a custom_id with the given prefix.
func ourID(customID, prefix string) (uuid.UUID, bool) {
	s, ok := strings.CutPrefix(customID, prefix)
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.FromString(s)
	return id, err == nil && id != uuid.Nil
}

func ignored(ev webhookEvent) error {
	return fmt.Errorf("%w: %s %s", ErrIgnored, ev.EventType, ev.ID)
}
