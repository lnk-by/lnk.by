package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
)

// now is the clock (tests move it).
var now = func() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

func withTx(ctx context.Context, f func(tx pgx.Tx) error) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin a transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func withConn[T any](ctx context.Context, f func(q Querier) (T, error)) (T, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	return f(conn)
}

const requestCols = `r.id, r.org_id, COALESCE(o.name, ''), r.type, r.decider, r.status, r.requester_id, COALESCE(rq.email, ''),
	COALESCE(rq.name, ''), r.title, r.payload, r.result, r.parent_id, r.decided_by, r.decided_at, r.expires_at, r.closed_at,
	r.created_at, r.updated_at, (SELECT count(*) FROM request_comment c WHERE c.request_id = r.id),
	EXISTS (SELECT 1 FROM platform_role p WHERE p.customer_id = r.requester_id AND p.role = 'superadmin')`

const requestFrom = ` FROM request r LEFT JOIN organization o ON o.id = r.org_id LEFT JOIN customer rq ON rq.id = r.requester_id`

func scanRequest(row pgx.Row) (*Request, error) {
	var r Request
	var result []byte
	err := row.Scan(&r.ID, &r.OrgID, &r.OrgName, &r.Type, &r.Decider, &r.Status, &r.RequesterID, &r.RequesterEmail, &r.RequesterName,
		&r.Title, &r.Payload, &result, &r.ParentID, &r.DecidedBy, &r.DecidedAt, &r.ExpiresAt, &r.ClosedAt, &r.CreatedAt, &r.UpdatedAt,
		&r.Comments, &r.requesterSuper)
	if len(result) > 0 {
		r.Result = result
	}
	return &r, err
}

func loadRequest(ctx context.Context, q Querier, id uuid.UUID, lock bool) (*Request, error) {
	sql := `SELECT ` + requestCols + requestFrom + ` WHERE r.id = $1`
	if lock {
		sql += ` FOR UPDATE OF r`
	}
	r, err := scanRequest(q.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load the request: %w", err)
	}
	return r, nil
}

// roles: is the actor the request's requester, one of its deciders?
func roles(ctx context.Context, q Querier, r *Request, a Actor) (requester, decider bool, err error) {
	requester = r.RequesterID != nil && *r.RequesterID == a.UserID
	if a.BlockedAccount {
		return requester, false, nil
	}
	switch r.Decider {
	case DeciderSuperadmins:
		decider = a.Superadmin
	case DeciderOrgAdmins:
		if r.OrgID != nil {
			decider, err = isOrgAdmin(ctx, q, *r.OrgID, a.UserID)
		}
	}
	return requester, decider, err
}

func isOrgAdmin(ctx context.Context, q Querier, org, user uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM membership WHERE organization_id = $1 AND customer_id = $2 AND role = 'admin')`, org, user).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("failed to check the membership: %w", err)
	}
	return ok, nil
}

// ---- create ------------------------------------------------------------------------------------------

// CreateInput is a new request.
type CreateInput struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// asker loads who asks in an organization.
func asker(ctx context.Context, q Querier, a Actor, org *uuid.UUID) (Asker, error) {
	as := Asker{UserID: a.UserID, OrgID: org, Superadmin: a.Superadmin, BlockedAccount: a.BlockedAccount}
	if org == nil {
		return as, nil
	}
	err := q.QueryRow(ctx, `SELECT o.name, COALESCE(o.status, 'active'), COALESCE(m.role, '')
		FROM organization o LEFT JOIN membership m ON m.organization_id = o.id AND m.customer_id = $2 WHERE o.id = $1`, *org, a.UserID).
		Scan(&as.OrgName, &as.OrgStatus, &as.OrgRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return as, fmt.Errorf("%w: organization", service.ErrNotFound)
	}
	return as, err
}

// Create files a request in org (the caller's active organization; nil = none).
func Create(ctx context.Context, a Actor, org *uuid.UUID, in CreateInput) (*Request, error) {
	t, ok := TypeOf(in.Type)
	if !ok {
		return nil, validation("unknown request type %q", in.Type)
	}
	if a.BlockedAccount && t.Name != TypeBlockedAppeal {
		return nil, forbidden("this account is blocked: only an appeal of the account is possible")
	}
	if len(in.Payload) == 0 || string(in.Payload) == "null" {
		in.Payload = json.RawMessage("{}")
	}
	var id uuid.UUID
	err := withTx(ctx, func(tx pgx.Tx) error {
		as, err := asker(ctx, tx, a, org)
		if err != nil {
			return err
		}
		d, err := t.Validate(ctx, tx, as, in.Payload)
		if err != nil {
			return err
		}
		if a.BlockedAccount && d.OrgID != nil {
			return forbidden("this account is blocked: only an appeal of the account is possible")
		}
		if d.OrgID != nil && as.OrgRole == "" {
			return forbidden("you are not a member of this organization")
		}
		if err := checkPending(ctx, tx, t, a.UserID, d.DedupKey); err != nil {
			return err
		}
		id, err = insert(ctx, tx, t, a, d, nil)
		return err
	})
	if err != nil {
		return nil, err
	}
	return withConn(ctx, func(q Querier) (*Request, error) { return loadRequest(ctx, q, id, false) })
}

// checkPending enforces the anti-spam limits: at most MaxPending pending requests per requester per type, and
// one per dedup key. Serialized per requester × type.
func checkPending(ctx context.Context, tx pgx.Tx, t *Type, user uuid.UUID, key string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('request:' || $1 || ':' || $2))`, user.String(), t.Name); err != nil {
		return err
	}
	var n int
	var dup *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT count(*), (array_agg(id) FILTER (WHERE $3 <> '' AND dedup_key = $3))[1]
		FROM request WHERE requester_id = $1 AND type = $2 AND status = 'pending'`, user, t.Name, key).Scan(&n, &dup)
	if err != nil {
		return fmt.Errorf("failed to count pending requests: %w", err)
	}
	if dup != nil {
		return conflict("you already asked for this: request %s is still pending", dup)
	}
	if n >= t.maxPending() {
		return conflict("you already have %d pending requests of this kind: wait for a decision or withdraw one", n)
	}
	return nil
}

// insert stores a validated request, audits it and tells the deciders.
func insert(ctx context.Context, tx pgx.Tx, t *Type, a Actor, d Draft, parent *uuid.UUID) (uuid.UUID, error) {
	title := clip(strings.TrimSpace(d.Title), MaxTitleLen)
	if title == "" {
		return uuid.Nil, validation("a request needs a title")
	}
	if t.Decider == DeciderOrgAdmins && d.OrgID == nil {
		return uuid.Nil, validation("this request needs an organization (X-Org-Id)")
	}
	payload, err := json.Marshal(d.Payload)
	if err != nil {
		return uuid.Nil, err
	}
	id := uuid.Must(uuid.NewV7())
	ts := now()
	expires := ts.Add(t.expiry())
	if _, err := tx.Exec(ctx, `INSERT INTO request (id, org_id, type, decider, status, requester_id, title, payload, dedup_key, parent_id, expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 'pending', $5, $6, $7, $8, $9, $10, $11, $11)`,
		id, d.OrgID, t.Name, t.Decider, a.UserID, title, payload, d.DedupKey, parent, expires, ts); err != nil {
		return uuid.Nil, fmt.Errorf("failed to store the request: %w", err)
	}
	r, err := loadRequest(ctx, tx, id, false)
	if err != nil {
		return uuid.Nil, err
	}
	if err := record(ctx, tx, a, r, "request.created", map[string]any{"type": t.Name, "title": title, "parentId": parent}); err != nil {
		return uuid.Nil, err
	}
	return id, announce(ctx, tx, r, a, eventCreated, "")
}

// ---- list and read -----------------------------------------------------------------------------------

// Box is which requests a list shows.
const (
	BoxMine   = "mine"   // the caller asked
	BoxDecide = "decide" // addressed to the caller
)

// ListQuery narrows a list.
type ListQuery struct {
	Box    string
	Status string
	Type   string
	Limit  int
	Offset int
}

// Page is a page of requests, newest first.
type Page struct {
	Requests []*Request `json:"requests"`
	Total    int        `json:"total"`
}

// boxWhere: $1 user, $2 superadmin, $3 blocked account.
func boxWhere(box string) (string, error) {
	switch box {
	case BoxMine, "":
		return `r.requester_id = $1 AND $2::bool IS NOT NULL AND $3::bool IS NOT NULL`, nil // $2, $3 typed, unused
	case BoxDecide:
		return `NOT $3::bool AND r.requester_id IS DISTINCT FROM $1 AND (
			(r.decider = 'superadmins' AND $2::bool)
			OR (r.decider = 'org_admins' AND EXISTS (SELECT 1 FROM membership m WHERE m.organization_id = r.org_id AND m.customer_id = $1 AND m.role = 'admin')))`, nil
	}
	return "", validation("box must be mine or decide")
}

// List returns the caller's requests (box mine) or those addressed to them (box decide).
func List(ctx context.Context, a Actor, q ListQuery) (*Page, error) {
	where, err := boxWhere(q.Box)
	if err != nil {
		return nil, err
	}
	if q.Status != "" && q.Status != StatusPending && q.Status != StatusApproved && q.Status != StatusRejected &&
		q.Status != StatusWithdrawn && q.Status != StatusExpired && q.Status != "closed" {
		return nil, validation("status must be pending, approved, rejected, withdrawn, expired or closed")
	}
	if q.Type != "" {
		if _, ok := TypeOf(q.Type); !ok {
			return nil, validation("unknown request type %q", q.Type)
		}
	}
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = defaultListLimit
	}
	q.Offset = max(q.Offset, 0)
	where += ` AND ($4 = '' OR r.status = $4 OR ($4 = 'closed' AND r.status <> 'pending')) AND ($5 = '' OR r.type = $5)`
	args := []any{a.UserID, a.Superadmin, a.BlockedAccount, q.Status, q.Type}
	return withConn(ctx, func(c Querier) (*Page, error) {
		p := &Page{Requests: []*Request{}}
		if err := c.QueryRow(ctx, `SELECT count(*) FROM request r WHERE `+where, args...).Scan(&p.Total); err != nil {
			return nil, fmt.Errorf("failed to count requests: %w", err)
		}
		rows, err := c.Query(ctx, `SELECT `+requestCols+requestFrom+` WHERE `+where+
			` ORDER BY (r.status = 'pending') DESC, r.created_at DESC LIMIT $6 OFFSET $7`, append(args, q.Limit, q.Offset)...)
		if err != nil {
			return nil, fmt.Errorf("failed to list requests: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanRequest(rows)
			if err != nil {
				return nil, err
			}
			p.Requests = append(p.Requests, r)
		}
		return p, rows.Err()
	})
}

// Summary is the counts of the sidebar badge.
type Summary struct {
	ToDecide int `json:"toDecide"` // pending requests addressed to the caller
	MineOpen int `json:"mineOpen"` // the caller's pending requests
}

// Summarize counts the caller's pending requests in both boxes.
func Summarize(ctx context.Context, a Actor) (*Summary, error) {
	decide, _ := boxWhere(BoxDecide)
	return withConn(ctx, func(c Querier) (*Summary, error) {
		var s Summary
		err := c.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM request r WHERE r.status = 'pending' AND `+decide+`),
			(SELECT count(*) FROM request r WHERE r.status = 'pending' AND r.requester_id = $1)`,
			a.UserID, a.Superadmin, a.BlockedAccount).Scan(&s.ToDecide, &s.MineOpen)
		if err != nil {
			return nil, fmt.Errorf("failed to count requests: %w", err)
		}
		return &s, nil
	})
}

// Get returns a request with its thread, if the caller is its requester or one of its deciders (else
// ErrNotFound: others don't learn it exists).
func Get(ctx context.Context, a Actor, id uuid.UUID) (*Thread, error) {
	return withConn(ctx, func(q Querier) (*Thread, error) {
		r, err := loadRequest(ctx, q, id, false)
		if err != nil {
			return nil, err
		}
		isReq, isDec, err := roles(ctx, q, r, a)
		if err != nil {
			return nil, err
		}
		if !isReq && !isDec {
			return nil, notFound()
		}
		th := &Thread{Request: *r, IsRequester: isReq}
		pending := r.Status == StatusPending
		th.CanComment = r.Comments < MaxComments
		th.CanWithdraw = isReq && pending
		th.CanDecide = isDec && !isReq && pending
		if th.Thread, err = comments(ctx, q, r, a); err != nil {
			return nil, err
		}
		var child uuid.UUID
		switch err := q.QueryRow(ctx, `SELECT id FROM request WHERE parent_id = $1 ORDER BY created_at LIMIT 1`, id).Scan(&child); {
		case err == nil:
			th.ForwardedTo = &child
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}
		if !a.Superadmin && r.requesterSuper {
			th.RequesterEmail, th.RequesterName = "", ""
		}
		return th, nil
	})
}

func comments(ctx context.Context, q Querier, r *Request, a Actor) ([]Comment, error) {
	rows, err := q.Query(ctx, `SELECT c.id, c.author_id, COALESCE(cu.email, ''), COALESCE(cu.name, ''), c.kind, c.body, c.created_at,
			EXISTS (SELECT 1 FROM platform_role p WHERE p.customer_id = c.author_id AND p.role = 'superadmin')
		FROM request_comment c LEFT JOIN customer cu ON cu.id = c.author_id
		WHERE c.request_id = $1 ORDER BY c.created_at, c.id`, r.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load the thread: %w", err)
	}
	defer rows.Close()
	out := []Comment{}
	for rows.Next() {
		var c Comment
		var super bool
		if err := rows.Scan(&c.ID, &c.AuthorID, &c.AuthorEmail, &c.AuthorName, &c.Kind, &c.Body, &c.CreatedAt, &super); err != nil {
			return nil, err
		}
		switch {
		case c.AuthorID == nil:
			c.AuthorRole = "system"
		case r.RequesterID != nil && *c.AuthorID == *r.RequesterID:
			c.AuthorRole = "requester"
		default:
			c.AuthorRole = "decider"
		}
		// a superadmin's identity stays with superadmins (others see "lnk.by", as in the audit log)
		if super && !a.Superadmin && (r.Decider == DeciderSuperadmins || c.AuthorRole == "decider") {
			c.AuthorID, c.AuthorEmail, c.AuthorName = nil, "", ""
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ---- comment, withdraw, decide -----------------------------------------------------------------------

func cleanText(s, what string, required bool) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "" && required:
		return "", validation("%s is required", what)
	case len([]rune(s)) > MaxTextLen:
		return "", validation("%s is at most %d characters", what, MaxTextLen)
	}
	return s, nil
}

func addComment(ctx context.Context, tx pgx.Tx, request uuid.UUID, author *uuid.UUID, kind, body string) error {
	if body == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO request_comment (id, request_id, author_id, kind, body, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.Must(uuid.NewV7()), request, author, kind, clip(body, MaxTextLen), now())
	if err != nil {
		return fmt.Errorf("failed to add to the thread: %w", err)
	}
	_, err = tx.Exec(ctx, `UPDATE request SET updated_at = $2 WHERE id = $1`, request, now())
	return err
}

// Comment adds a comment to a request's thread (its requester or a decider).
func AddComment(ctx context.Context, a Actor, id uuid.UUID, body string) (*Thread, error) {
	body, err := cleanText(body, "comment", true)
	if err != nil {
		return nil, err
	}
	err = withTx(ctx, func(tx pgx.Tx) error {
		r, err := loadRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		isReq, isDec, err := roles(ctx, tx, r, a)
		if err != nil {
			return err
		}
		if !isReq && !isDec {
			return notFound()
		}
		if r.Comments >= MaxComments {
			return conflict("this thread has reached %d comments: file a new request", MaxComments)
		}
		uid := a.UserID
		if err := addComment(ctx, tx, id, &uid, KindComment, body); err != nil {
			return err
		}
		if err := record(ctx, tx, a, r, "request.commented", map[string]any{"comment": clip(body, 200)}); err != nil {
			return err
		}
		return announce(ctx, tx, r, a, eventCommented, body)
	})
	if err != nil {
		return nil, err
	}
	return Get(ctx, a, id)
}

// Withdraw closes a pending request (its requester only).
func Withdraw(ctx context.Context, a Actor, id uuid.UUID) (*Thread, error) {
	err := withTx(ctx, func(tx pgx.Tx) error {
		r, err := loadRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		isReq, isDec, err := roles(ctx, tx, r, a)
		if err != nil {
			return err
		}
		switch {
		case !isReq && !isDec:
			return notFound()
		case !isReq:
			return forbidden("only the requester may withdraw a request")
		case r.Status != StatusPending:
			return conflict("this request is already %s", r.Status)
		}
		ts := now()
		if _, err := tx.Exec(ctx, `UPDATE request SET status = 'withdrawn', closed_at = $2, updated_at = $2 WHERE id = $1`, id, ts); err != nil {
			return fmt.Errorf("failed to withdraw the request: %w", err)
		}
		r.Status, r.ClosedAt = StatusWithdrawn, &ts
		if err := addComment(ctx, tx, id, nil, KindSystem, "Withdrawn by the requester."); err != nil {
			return err
		}
		if err := record(ctx, tx, a, r, "request.withdrawn", nil); err != nil {
			return err
		}
		return announce(ctx, tx, r, a, eventDecided, "")
	})
	if err != nil {
		return nil, err
	}
	return Get(ctx, a, id)
}

// DecideInput is a decision: an optional comment and the type's options (approve only).
type DecideInput struct {
	Comment string
	Params  json.RawMessage
}

// Approve approves a pending request and applies it (the type's Approve hook) in the same transaction.
func Approve(ctx context.Context, a Actor, id uuid.UUID, in DecideInput) (*Thread, error) {
	return decide(ctx, a, id, true, in)
}

// Reject rejects a pending request.
func Reject(ctx context.Context, a Actor, id uuid.UUID, in DecideInput) (*Thread, error) {
	return decide(ctx, a, id, false, in)
}

func decide(ctx context.Context, a Actor, id uuid.UUID, approve bool, in DecideInput) (*Thread, error) {
	comment, err := cleanText(in.Comment, "comment", false)
	if err != nil {
		return nil, err
	}
	if len(in.Params) == 0 || string(in.Params) == "null" {
		in.Params = json.RawMessage("{}")
	}
	err = withTx(ctx, func(tx pgx.Tx) error {
		r, err := loadRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		isReq, isDec, err := roles(ctx, tx, r, a)
		if err != nil {
			return err
		}
		ts := now()
		switch {
		case !isReq && !isDec:
			return notFound()
		case isReq:
			return forbidden("you can't decide your own request")
		case r.Status != StatusPending:
			return conflict("this request is already %s", r.Status)
		case r.ExpiresAt != nil && !r.ExpiresAt.After(ts):
			return conflict("this request has expired")
		}
		t, ok := TypeOf(r.Type)
		if !ok {
			return fmt.Errorf("request %s has an unknown type %q", r.ID, r.Type)
		}
		status, action := StatusRejected, "request.rejected"
		var out Outcome
		if approve {
			status, action = StatusApproved, "request.approved"
			if t.Approve != nil {
				if out, err = t.Approve(ctx, tx, r, Decision{By: a.UserID, Comment: comment, Params: in.Params, Now: ts}); err != nil {
					return err
				}
			}
		}
		if out.Forward != nil {
			childID, err := forward(ctx, tx, a, r, out.Forward)
			if err != nil {
				return err
			}
			if out.Result == nil {
				out.Result = map[string]any{}
			}
			out.Result["forwardedTo"] = childID.String()
		}
		var result []byte
		if out.Result != nil {
			if result, err = json.Marshal(out.Result); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE request SET status = $2, result = $3, decided_by = $4, decided_at = $5, closed_at = $5, updated_at = $5 WHERE id = $1`,
			id, status, result, a.UserID, ts); err != nil {
			return fmt.Errorf("failed to record the decision: %w", err)
		}
		r.Status, r.Result, r.DecidedBy, r.DecidedAt, r.ClosedAt = status, result, &a.UserID, &ts, &ts
		uid := a.UserID
		note := comment
		if note == "" {
			note = map[bool]string{true: "Approved.", false: "Rejected."}[approve]
		}
		if err := addComment(ctx, tx, id, &uid, KindDecision, note); err != nil {
			return err
		}
		if err := addComment(ctx, tx, id, nil, KindSystem, out.Note); err != nil {
			return err
		}
		if err := record(ctx, tx, a, r, action, map[string]any{"comment": clip(comment, 200), "result": out.Result}); err != nil {
			return err
		}
		if err := announce(ctx, tx, r, a, eventDecided, comment); err != nil {
			return err
		}
		return tellParent(ctx, tx, r)
	})
	if err != nil {
		return nil, err
	}
	return Get(ctx, a, id)
}

// forward files the request an approval forwards (more capacity → custom plan), validated as its own type,
// without the anti-spam limits (the approver didn't choose to ask twice).
func forward(ctx context.Context, tx pgx.Tx, a Actor, parent *Request, f *Forward) (uuid.UUID, error) {
	t, ok := TypeOf(f.Type)
	if !ok {
		return uuid.Nil, fmt.Errorf("forward to an unknown type %q", f.Type)
	}
	raw, err := json.Marshal(f.Payload)
	if err != nil {
		return uuid.Nil, err
	}
	by := Actor{UserID: f.Requester, Email: a.Email, Superadmin: a.Superadmin}
	as, err := asker(ctx, tx, by, f.OrgID)
	if err != nil {
		return uuid.Nil, err
	}
	d, err := t.Validate(ctx, tx, as, raw)
	if err != nil {
		return uuid.Nil, err
	}
	return insert(ctx, tx, t, by, d, &parent.ID)
}

// tellParent: when a forwarded request is decided, the request it came from says how it ended, and its
// requester hears about it.
func tellParent(ctx context.Context, tx pgx.Tx, r *Request) error {
	if r.ParentID == nil {
		return nil
	}
	p, err := loadRequest(ctx, tx, *r.ParentID, false)
	if errors.Is(err, service.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := addComment(ctx, tx, p.ID, nil, KindSystem, fmt.Sprintf("The forwarded request “%s” was %s.", r.Title, r.Status)); err != nil {
		return err
	}
	return notifyParent(ctx, tx, p, r)
}

// ---- maintenance -------------------------------------------------------------------------------------

// MaintainReport is what Maintain did.
type MaintainReport struct {
	Expired int
	Purged  int64
}

// Maintain expires pending requests past their expiry (telling their requesters) and deletes closed requests
// older than the retention (docs/REQUESTS.md, "Retention").
func Maintain(ctx context.Context, at time.Time) (MaintainReport, error) {
	var rep MaintainReport
	ctx = audit.WithSystem(ctx, "requests")
	err := withTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE request SET status = 'expired', closed_at = $1, updated_at = $1
			WHERE status = 'pending' AND expires_at <= $1 RETURNING id`, at)
		if err != nil {
			return fmt.Errorf("failed to expire requests: %w", err)
		}
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := loadRequest(ctx, tx, id, false)
			if err != nil {
				return err
			}
			if err := addComment(ctx, tx, id, nil, KindSystem, "Expired without a decision."); err != nil {
				return err
			}
			if err := record(ctx, tx, Actor{}, r, "request.expired", nil); err != nil {
				return err
			}
			if err := notifyExpired(ctx, tx, r); err != nil {
				return err
			}
		}
		rep.Expired = len(ids)
		tag, err := tx.Exec(ctx, `DELETE FROM request WHERE closed_at IS NOT NULL AND closed_at < $1`, at.Add(-ClosedRetention))
		if err != nil {
			return fmt.Errorf("failed to purge closed requests: %w", err)
		}
		rep.Purged = tag.RowsAffected()
		return nil
	})
	return rep, err
}

// ---- audit -------------------------------------------------------------------------------------------

func record(ctx context.Context, tx pgx.Tx, a Actor, r *Request, action string, changes map[string]any) error {
	e := audit.Entry{Action: action, OrgID: r.OrgID, ObjectType: "request", ObjectID: r.ID.String(), ObjectLabel: r.Title}
	if len(changes) > 0 {
		clean := map[string]any{}
		for k, v := range changes {
			if v != nil && v != "" {
				clean[k] = v
			}
		}
		if len(clean) > 0 {
			e.Changes = audit.Fields(clean)
		}
	}
	// outside an HTTP request (tests, jobs) the entry names the actor itself
	if rq := audit.RequestFrom(ctx); (rq == nil || rq.Actor().Kind == "") && a.UserID != uuid.Nil {
		uid := a.UserID
		e.Actor = &audit.Actor{Kind: audit.ActorUser, UserID: &uid, Email: a.Email, Superadmin: a.Superadmin}
	}
	return audit.Record(ctx, tx, e)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// RunLoop runs Maintain now and then every interval until ctx is done. Errors are logged.
func RunLoop(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if rep, err := Maintain(ctx, time.Now()); err != nil {
			slog.Warn("request maintenance failed", "error", err)
		} else if rep.Expired+int(rep.Purged) > 0 {
			slog.Info("request maintenance", "expired", rep.Expired, "purged", rep.Purged)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
