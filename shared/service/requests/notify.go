package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service/notify"
)

// Every request event tells the other side (docs/REQUESTS.md, "Notifications and audit"): an inbox item per
// recipient (in the same transaction) and, for a request of an organization, a notify event for its
// subscriptions (Slack, Teams, webhooks).

type event int

const (
	eventCreated event = iota
	eventCommented
	eventDecided // approved, rejected or withdrawn
)

// Inbox item sources (users can mute each like an alert type).
const (
	SourceCreated   = "request.created"
	SourceCommented = "request.commented"
	SourceDecided   = "request.decided"
	SourceExpired   = "request.expired"
)

func link(id uuid.UUID) string { return "/requests/" + id.String() }

// deciders lists who decides r.
func deciders(ctx context.Context, q Querier, r *Request) ([]uuid.UUID, error) {
	var rows pgx.Rows
	var err error
	switch {
	case r.Decider == DeciderSuperadmins:
		rows, err = q.Query(ctx, `SELECT customer_id FROM platform_role WHERE role = 'superadmin'`)
	case r.OrgID != nil:
		rows, err = q.Query(ctx, `SELECT customer_id FROM membership WHERE organization_id = $1 AND role = 'admin'`, *r.OrgID)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list the deciders: %w", err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func without(ids []uuid.UUID, skip uuid.UUID) []uuid.UUID {
	out := ids[:0:0]
	for _, id := range ids {
		if id != skip {
			out = append(out, id)
		}
	}
	return out
}

// announce tells the other side about e (by actor a) and publishes the notify event.
func announce(ctx context.Context, tx pgx.Tx, r *Request, a Actor, e event, comment string) error {
	var to []uuid.UUID
	var title, source, severity string
	params := noteParams(r)
	switch e {
	case eventCreated:
		ds, err := deciders(ctx, tx, r)
		if err != nil {
			return err
		}
		to, source, title = ds, SourceCreated, "New request: "+r.Title
		if r.OrgName != "" && r.Decider == DeciderSuperadmins {
			title += " (" + r.OrgName + ")"
		}
	case eventCommented:
		ds, err := deciders(ctx, tx, r)
		if err != nil {
			return err
		}
		to = ds
		if r.RequesterID != nil {
			to = append(to, *r.RequesterID)
		}
		source, title = SourceCommented, "New comment on: "+r.Title
	case eventDecided:
		source = SourceDecided
		if r.Status == StatusWithdrawn {
			ds, err := deciders(ctx, tx, r)
			if err != nil {
				return err
			}
			to, title = ds, "Request withdrawn: "+r.Title
		} else {
			if r.RequesterID != nil {
				to = []uuid.UUID{*r.RequesterID}
			}
			title = map[string]string{StatusApproved: "Request approved: ", StatusRejected: "Request rejected: "}[r.Status] + r.Title
			if r.Status == StatusRejected {
				severity = notify.SeverityWarning
			}
		}
	}
	to = without(to, a.UserID)
	if len(to) > 0 {
		if err := notify.NotifyUsersTx(ctx, tx, notify.Note{
			OrgID: r.OrgID, UserIDs: to, Severity: severity, Title: clip(title, MaxTitleLen), Body: clip(comment, 300),
			Link: link(r.ID), Source: source, Params: params,
		}); err != nil {
			return err
		}
	}
	if r.OrgID == nil {
		return nil // notify events belong to an organization
	}
	typ := map[event]string{eventCreated: notify.TypeRequestCreated, eventCommented: notify.TypeRequestCommented, eventDecided: notify.TypeRequestDecided}[e]
	ev, err := notify.NewRequestEvent(typ, *r.OrgID, notify.RequestData{
		Request: notify.RequestRef{ID: r.ID.String(), Type: r.Type, Status: r.Status, Title: r.Title, Link: link(r.ID)},
		Actor:   actorOf(ctx, tx, a),
		Comment: comment,
	})
	if err != nil {
		return err
	}
	return notify.PublishTx(ctx, tx, ev)
}

// noteParams are an inbox item's parameters: enough for the web to word it in the user's language (the type,
// the status and the payload's short fields), never the free text.
func noteParams(r *Request) map[string]any {
	p := map[string]any{"requestId": r.ID.String(), "type": r.Type, "status": r.Status, "title": r.Title}
	if r.OrgName != "" {
		p["orgName"] = r.OrgName
	}
	var short struct {
		Meter  string `json:"meter"`
		Amount int    `json:"amount"`
		Kind   string `json:"kind"`
		Value  string `json:"value"`
	}
	if json.Unmarshal(r.Payload, &short) == nil {
		for k, v := range map[string]any{"meter": short.Meter, "kind": short.Kind, "value": clip(short.Value, 200)} {
			if v != "" {
				p[k] = v
			}
		}
		if short.Amount > 0 {
			p["amount"] = short.Amount
		}
	}
	return p
}

func actorOf(ctx context.Context, q Querier, a Actor) notify.Actor {
	if a.UserID == uuid.Nil {
		return notify.Actor{}
	}
	out := notify.Actor{ID: a.UserID.String(), Email: a.Email}
	var email, name string
	if err := q.QueryRow(ctx, `SELECT email, name FROM customer WHERE id = $1`, a.UserID).Scan(&email, &name); err == nil {
		out.Email, out.Name = email, name
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return out
	}
	if a.Superadmin {
		out = notify.Actor{Name: "lnk.by"} // support stays anonymous to the organization (as in the audit log)
	}
	return out
}

// notifyParent tells the requester of a forwarded request's parent how the forwarded one ended.
func notifyParent(ctx context.Context, tx pgx.Tx, parent, child *Request) error {
	if parent.RequesterID == nil {
		return nil
	}
	return notify.NotifyUsersTx(ctx, tx, notify.Note{
		OrgID: parent.OrgID, UserIDs: []uuid.UUID{*parent.RequesterID}, Title: clip("Forwarded request "+child.Status+": "+parent.Title, MaxTitleLen),
		Link: link(parent.ID), Source: SourceDecided,
		Params: withParams(noteParams(parent), map[string]any{"status": child.Status, "forwarded": true}),
	})
}

// notifyExpired tells a requester their request expired.
func notifyExpired(ctx context.Context, tx pgx.Tx, r *Request) error {
	if r.RequesterID == nil {
		return nil
	}
	return notify.NotifyUsersTx(ctx, tx, notify.Note{
		OrgID: r.OrgID, UserIDs: []uuid.UUID{*r.RequesterID}, Title: clip("Request expired: "+r.Title, MaxTitleLen),
		Link: link(r.ID), Source: SourceExpired,
		Params: withParams(noteParams(r), map[string]any{"status": StatusExpired}),
	})
}

func withParams(p, more map[string]any) map[string]any {
	for k, v := range more {
		p[k] = v
	}
	return p
}
