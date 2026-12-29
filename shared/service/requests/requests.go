// Package requests is "requests with threads" (docs/REQUESTS.md): a structured, asynchronous conversation about
// one thing that needs a decision — more capacity, a custom plan, an appeal of a block. A request has a type,
// a status, a comment thread and Approve / Reject actions; Approve applies the change itself, in the same
// transaction as the decision, through the type's hook. Types plug in through Register.
package requests

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/service"
)

// Statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusWithdrawn = "withdrawn"
	StatusExpired   = "expired"
)

// Who decides.
const (
	DeciderOrgAdmins   = "org_admins"  // the admins of the request's organization
	DeciderSuperadmins = "superadmins" // every superadmin
)

// Comment kinds.
const (
	KindComment  = "comment"
	KindDecision = "decision"
	KindSystem   = "system"
)

// Limits (docs/REQUESTS.md, "Limits").
const (
	MaxTextLen       = 2000                 // a comment, a reason, a message, an explanation
	MaxTitleLen      = 200                  // a request's title
	MaxComments      = 200                  // per request
	DefaultMaxOpen   = 3                    // pending requests per requester per type
	DefaultExpiry    = 30 * 24 * time.Hour  // a pending request expires
	ClosedRetention  = 365 * 24 * time.Hour // a closed request is deleted
	defaultListLimit = 50
)

// Querier is what a type's Validate may read with (a pooled connection or a transaction).
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Asker is who files a request, as a type's Validate sees them.
type Asker struct {
	UserID         uuid.UUID
	OrgID          *uuid.UUID // the active organization (nil: none)
	OrgName        string
	OrgRole        string // admin | member | "" (not a member of OrgID)
	OrgStatus      string // the organization's status (active, blocked…)
	Superadmin     bool
	BlockedAccount bool // the asker's account is blocked: only an appeal of it is possible
}

// Draft is a validated request, ready to store.
type Draft struct {
	OrgID    *uuid.UUID // the organization it belongs to (a type may clear it, e.g. an appeal of an account)
	Title    string
	Payload  any    // the normalized payload, stored as JSON
	DedupKey string // one pending request per requester × type × key ("" = no dedup)
}

// Decision is a decider's approval, as a type's Approve sees it.
type Decision struct {
	By      uuid.UUID
	Comment string
	Params  json.RawMessage // the type's own decision options ({} when none)
	Now     time.Time
}

// Forward asks the service to file a new request in the same transaction (more capacity → custom plan).
type Forward struct {
	Type      string
	Requester uuid.UUID
	OrgID     *uuid.UUID
	Payload   any
}

// Outcome is what Approve did.
type Outcome struct {
	Result  map[string]any // stored as the request's result
	Note    string         // a system comment for the thread ("" = none)
	Forward *Forward
}

// Type is one kind of request.
type Type struct {
	Name       string
	Decider    string
	MaxPending int           // per requester; 0 = DefaultMaxOpen
	Expiry     time.Duration // 0 = DefaultExpiry
	// Validate normalizes the payload and checks that the asker may file it.
	Validate func(ctx context.Context, q Querier, a Asker, payload json.RawMessage) (Draft, error)
	// Approve applies the decision inside tx; nil = approving only records it.
	Approve func(ctx context.Context, tx pgx.Tx, r *Request, d Decision) (Outcome, error)
}

var (
	regMu    sync.RWMutex
	registry = map[string]*Type{}
)

// Register adds a type (panics on a duplicate or an incomplete type: a programming error).
func Register(t *Type) {
	if t.Name == "" || t.Validate == nil || (t.Decider != DeciderOrgAdmins && t.Decider != DeciderSuperadmins) {
		panic(fmt.Sprintf("requests: incomplete type %q", t.Name))
	}
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := registry[t.Name]; dup {
		panic(fmt.Sprintf("requests: type %q registered twice", t.Name))
	}
	registry[t.Name] = t
}

// TypeOf returns a registered type.
func TypeOf(name string) (*Type, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	t, ok := registry[name]
	return t, ok
}

// Types lists the registered type names, sorted.
func Types() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (t *Type) maxPending() int {
	if t.MaxPending > 0 {
		return t.MaxPending
	}
	return DefaultMaxOpen
}

func (t *Type) expiry() time.Duration {
	if t.Expiry > 0 {
		return t.Expiry
	}
	return DefaultExpiry
}

// Request is the API view of a request.
type Request struct {
	ID             uuid.UUID       `json:"id"`
	OrgID          *uuid.UUID      `json:"orgId,omitempty"`
	OrgName        string          `json:"orgName,omitempty"`
	Type           string          `json:"type"`
	Decider        string          `json:"decider"`
	Status         string          `json:"status"`
	RequesterID    *uuid.UUID      `json:"requesterId,omitempty"`
	RequesterEmail string          `json:"requesterEmail,omitempty"`
	RequesterName  string          `json:"requesterName,omitempty"`
	Title          string          `json:"title"`
	Payload        json.RawMessage `json:"payload"`
	Result         json.RawMessage `json:"result,omitempty"`
	ParentID       *uuid.UUID      `json:"parentId,omitempty"`
	DecidedBy      *uuid.UUID      `json:"decidedBy,omitempty"`
	DecidedAt      *time.Time      `json:"decidedAt,omitempty"`
	ExpiresAt      *time.Time      `json:"expiresAt,omitempty"`
	ClosedAt       *time.Time      `json:"closedAt,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	Comments       int             `json:"comments"`
	requesterSuper bool
}

// Comment is one entry of a thread.
type Comment struct {
	ID          uuid.UUID  `json:"id"`
	AuthorID    *uuid.UUID `json:"authorId,omitempty"`
	AuthorEmail string     `json:"authorEmail,omitempty"`
	AuthorName  string     `json:"authorName,omitempty"`
	// AuthorRole: requester | decider | system. A superadmin's identity is shown to superadmins only; others
	// see "lnk.by" (as the audit log shows support).
	AuthorRole string    `json:"authorRole"`
	Kind       string    `json:"kind"` // comment | decision | system
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Thread is a request with its comments and what the caller may do.
type Thread struct {
	Request
	Thread      []Comment  `json:"thread"`
	ForwardedTo *uuid.UUID `json:"forwardedTo,omitempty"` // the request this one was forwarded as
	CanComment  bool       `json:"canComment"`
	CanWithdraw bool       `json:"canWithdraw"`
	CanDecide   bool       `json:"canDecide"`
	IsRequester bool       `json:"isRequester"`
}

// Actor is who calls the service.
type Actor struct {
	UserID         uuid.UUID
	Email          string
	Superadmin     bool
	BlockedAccount bool // a blocked account: its own requests and an appeal of the account only
}

func validation(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{service.ErrValidation}, args...)...)
}

func forbidden(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{service.ErrForbidden}, args...)...)
}

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{service.ErrConflict}, args...)...)
}

func notFound() error {
	return fmt.Errorf("%w: request", service.ErrNotFound)
}
