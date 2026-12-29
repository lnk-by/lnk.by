// Package audit is the audit log (docs/AUDIT.md): who did what, when, from where, to which object, with the
// before/after of the fields that changed. Entries go to one append-only table (audit_log, partitioned by
// month), in the same transaction as the change where there is one (Record) or on their own (Log).
//
// The actor, client IP, user agent and request id come from the context: the HTTP layer attaches a *Request
// (WithRequest) and fills in the actor once the caller is authenticated; background jobs use WithSystem.
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
)

// ActorKind tells who acted.
type ActorKind string

const (
	ActorUser      ActorKind = "user"      // a signed-in user
	ActorAPIToken  ActorKind = "api_token" // a user's API token
	ActorSystem    ActorKind = "system"    // a background job or automatic moderation
	ActorSupport   ActorKind = "support"   // a superadmin acting inside an organization they are not a member of
	ActorAnonymous ActorKind = "anonymous" // nobody signed in (e.g. a failed sign-in)
)

// Result of the action.
const (
	ResultSuccess = "success"
	ResultFailure = "failure"
)

// Actor is who performed an action.
type Actor struct {
	Kind      ActorKind
	UserID    *uuid.UUID
	Email     string
	TokenID   *uuid.UUID
	TokenName string
	System    string // the component, for ActorSystem

	// Superadmin marks a platform superadmin; with an org entry they are not a member of, the entry's actor
	// kind becomes ActorSupport.
	Superadmin bool
	// MemberOf is the organization the caller is a verified member of in this request (the active org), so
	// the support check needs no lookup in the common case.
	MemberOf *uuid.UUID
}

// Change is one field's before and after. A secret field records only whether it was set (Note
// "redacted"); a bulky one only that it changed (Note "omitted").
type Change struct {
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
	Note   string `json:"note,omitempty"`
}

// Entry is one audit-log row.
type Entry struct {
	ID          uuid.UUID         `json:"id"`
	OccurredAt  time.Time         `json:"occurredAt"`
	OrgID       *uuid.UUID        `json:"orgId,omitempty"`
	OrgName     string            `json:"orgName,omitempty"`
	ActorKind   ActorKind         `json:"actorKind"`
	ActorID     *uuid.UUID        `json:"actorId,omitempty"`
	ActorEmail  string            `json:"actorEmail,omitempty"`
	TokenID     *uuid.UUID        `json:"tokenId,omitempty"`
	TokenName   string            `json:"tokenName,omitempty"`
	ActorSystem string            `json:"actorSystem,omitempty"`
	Action      string            `json:"action"`
	ObjectType  string            `json:"objectType,omitempty"`
	ObjectID    string            `json:"objectId,omitempty"`
	ObjectLabel string            `json:"objectLabel,omitempty"`
	Changes     map[string]Change `json:"changes,omitempty"`
	Result      string            `json:"result"`
	HTTPStatus  int               `json:"httpStatus,omitempty"`
	Route       string            `json:"route,omitempty"`
	ClientIP    string            `json:"clientIp,omitempty"`
	UserAgent   string            `json:"userAgent,omitempty"`
	RequestID   string            `json:"requestId,omitempty"`

	// Actor overrides the context's actor when set (sign-in events, where nobody is signed in yet).
	Actor *Actor `json:"-"`
	// Automatic marks an entry written by the request middleware (it does not count as an explicit entry).
	Automatic bool `json:"-"`
}

// ---- request context ---------------------------------------------------------------------------------

// Request is the per-request audit state the HTTP layer attaches to the context. It is filled in as the
// request is processed (the actor is known only after authentication), so it travels by pointer.
type Request struct {
	mu        sync.Mutex
	actor     Actor
	IP        string
	UserAgent string
	RequestID string
	// Route is the request's method and route template ("POST /shorturls"): explicit entries recorded during
	// the request carry it too, so API usage can be counted per route (docs/AUDIT.md, "API usage analytics").
	Route    string
	explicit int
}

// SetActor records who is acting in this request.
func (r *Request) SetActor(a Actor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actor = a
}

// Actor returns who is acting in this request.
func (r *Request) Actor() Actor {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.actor
}

// Explicit reports how many explicit entries this request has recorded. The request middleware writes its
// automatic entry only when there are none, so one action never shows up twice.
func (r *Request) Explicit() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.explicit
}

// MarkExplicit counts an explicit entry (also used by code that decides an action needs no entry at all).
func (r *Request) MarkExplicit() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.explicit++
}

type requestKey struct{}

// WithRequest attaches the request's audit state to ctx.
func WithRequest(ctx context.Context, r *Request) context.Context {
	return context.WithValue(ctx, requestKey{}, r)
}

// RequestFrom returns the request's audit state, or nil outside a request.
func RequestFrom(ctx context.Context) *Request {
	r, _ := ctx.Value(requestKey{}).(*Request)
	return r
}

// WithSystem returns a context whose entries are attributed to a system component (a background job).
func WithSystem(ctx context.Context, component string) context.Context {
	r := &Request{}
	r.SetActor(Actor{Kind: ActorSystem, System: component})
	return WithRequest(ctx, r)
}

// ---- writing -------------------------------------------------------------------------------------------

// Execer is satisfied by pgx.Tx, *pgxpool.Conn and *pgxpool.Pool.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Querier can also read (for the support check inside a transaction).
type querier interface {
	Execer
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// now is the clock (tests move it).
var now = func() time.Time { return time.Now().UTC() }

// Record writes e with q — pass the transaction that makes the change, so the entry commits or rolls back
// with it. The actor, IP, user agent and request id come from ctx unless e sets them.
func Record(ctx context.Context, q Execer, e Entry) error {
	if err := prepare(ctx, q, &e); err != nil {
		return err
	}
	if err := ensurePartition(ctx, e.OccurredAt); err != nil {
		return err
	}
	if _, err := q.Exec(ctx, insertSQL, insertArgs(&e)...); err != nil {
		return fmt.Errorf("failed to write audit entry %q: %w", e.Action, err)
	}
	if err := publishActivity(ctx, q, &e); err != nil {
		return fmt.Errorf("failed to publish audit entry %q: %w", e.Action, err)
	}
	if r := RequestFrom(ctx); r != nil && !e.Automatic {
		r.MarkExplicit()
	}
	return nil
}

// Log writes e on its own (for changes made without a transaction). A failure is logged, not returned: the
// change already happened.
func Log(ctx context.Context, e Entry) {
	conn, err := db.Get(ctx)
	if err != nil {
		slog.Error("audit: no DB connection", "action", e.Action, "error", err)
		return
	}
	defer conn.Release()
	if err := Record(ctx, conn, e); err != nil {
		slog.Error("audit: failed to write entry", "action", e.Action, "error", err)
	}
}

const insertSQL = `INSERT INTO audit_log (id, occurred_at, org_id, org_name, actor_kind, actor_id, actor_email, token_id, token_name,
	actor_system, action, object_type, object_id, object_label, changes, result, http_status, route, client_ip, user_agent, request_id)
VALUES ($1, $2, $3, COALESCE(NULLIF($4, ''), (SELECT name FROM organization WHERE id = $3)), $5, $6,
	COALESCE(NULLIF($7, ''), (SELECT email FROM customer WHERE id = $6)), $8, NULLIF($9, ''), NULLIF($10, ''), $11,
	NULLIF($12, ''), NULLIF($13, ''), NULLIF($14, ''), $15, $16, NULLIF($17, 0), NULLIF($18, ''), CAST(NULLIF($19::text, '') AS inet), NULLIF($20, ''), NULLIF($21, ''))`

func insertArgs(e *Entry) []any {
	var changes []byte
	if len(e.Changes) > 0 {
		changes, _ = json.Marshal(e.Changes)
	}
	return []any{e.ID, e.OccurredAt, e.OrgID, clip(e.OrgName, 255), string(e.ActorKind), e.ActorID, clip(e.ActorEmail, 255),
		e.TokenID, clip(e.TokenName, 128), clip(e.ActorSystem, 64), clip(e.Action, 96), clip(e.ObjectType, 48),
		clip(e.ObjectID, 128), clip(e.ObjectLabel, 255), changes, e.Result, e.HTTPStatus, clip(e.Route, 160), e.ClientIP,
		clip(e.UserAgent, 512), clip(e.RequestID, 64)}
}

// prepare fills in the id, time, actor and request details, and derives the support actor.
func prepare(ctx context.Context, q Execer, e *Entry) error {
	if e.Action == "" {
		return fmt.Errorf("audit entry without an action")
	}
	if e.ID == uuid.Nil {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		e.ID = id
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = now()
	}
	if e.Result == "" {
		e.Result = ResultSuccess
	}
	r := RequestFrom(ctx)
	actor := Actor{Kind: ActorAnonymous}
	if e.Actor != nil {
		actor = *e.Actor
	} else if r != nil {
		actor = r.Actor()
	}
	if actor.Kind == "" {
		actor.Kind = ActorAnonymous
		if actor.UserID != nil {
			actor.Kind = ActorUser
		}
	}
	if r != nil {
		if e.ClientIP == "" {
			e.ClientIP = r.IP
		}
		if e.UserAgent == "" {
			e.UserAgent = r.UserAgent
		}
		if e.RequestID == "" {
			e.RequestID = r.RequestID
		}
		if e.Route == "" {
			e.Route = r.Route
		}
	}
	if net.ParseIP(e.ClientIP) == nil {
		e.ClientIP = ""
	}
	if actor.Kind == ActorUser && actor.Superadmin && e.OrgID != nil && !isMember(ctx, q, actor, *e.OrgID) {
		actor.Kind = ActorSupport
	}
	e.ActorKind = actor.Kind
	if e.ActorID == nil {
		e.ActorID = actor.UserID
	}
	if e.ActorEmail == "" {
		e.ActorEmail = actor.Email
	}
	if e.TokenID == nil {
		e.TokenID = actor.TokenID
	}
	if e.TokenName == "" {
		e.TokenName = actor.TokenName
	}
	if e.ActorSystem == "" {
		e.ActorSystem = actor.System
	}
	return nil
}

// isMember reports whether a superadmin actor is a member of org (then they act as a member, not support).
func isMember(ctx context.Context, q Execer, a Actor, org uuid.UUID) bool {
	if a.MemberOf != nil && *a.MemberOf == org {
		return true
	}
	if a.UserID == nil {
		return false
	}
	const sql = "SELECT EXISTS (SELECT 1 FROM membership WHERE customer_id = $1 AND organization_id = $2)"
	var ok bool
	if rq, isQ := q.(querier); isQ {
		if err := rq.QueryRow(ctx, sql, *a.UserID, org).Scan(&ok); err == nil {
			return ok
		}
		return false
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return false
	}
	defer conn.Release()
	_ = conn.QueryRow(ctx, sql, *a.UserID, org).Scan(&ok)
	return ok
}

func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// ---- partitions ----------------------------------------------------------------------------------------

// ensured caches the months known to have a partition in this process, so a write costs one extra query per
// month at most. The partition is created through its own connection (not the caller's transaction), so a
// rolled-back change never takes the partition with it.
var ensured sync.Map

func monthOf(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func ensurePartition(ctx context.Context, t time.Time) error {
	m := monthOf(t)
	if _, ok := ensured.Load(m); ok {
		return nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT audit_ensure_partition($1::date)", m.Format("2006-01-02")); err != nil {
		return fmt.Errorf("failed to create the audit partition for %s: %w", m.Format("2006-01"), err)
	}
	ensured.Store(m, true)
	return nil
}

// forgetPartition drops a month from the cache (after the archive job drops its partition).
func forgetPartition(m time.Time) { ensured.Delete(monthOf(m)) }

// EnsurePartitions creates the partitions of the current month and the next `ahead` months.
func EnsurePartitions(ctx context.Context, ahead int) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT audit_ensure_partitions($1)", ahead); err != nil {
		return fmt.Errorf("failed to create audit partitions: %w", err)
	}
	return nil
}
