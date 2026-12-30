package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/gofrs/uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lnk.by/shared/db"
)

const IdParam = "id"

type CreateSQL[T any] string
type RetrieveSQL[T any] string
type UpdateSQL[T any] string
type DeleteSQL[T any] string
type ListSQL[T any] string

// Domain error sentinels. The service layer returns these (wrapped) instead of
// HTTP status codes; transports map them to a status via transport.StatusFor.
var (
	ErrInvalidInput = errors.New("invalid input")
	ErrValidation   = errors.New("validation failed")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("conflict")
	ErrForbidden    = errors.New("forbidden")  // not allowed by the caller's plan / role
	ErrUnsafeURL    = errors.New("unsafe URL") // target refused by phishing/malware screening
	ErrTooLarge     = errors.New("too large")  // an upload above the plan's per-file limit or storage quota

	ErrNameRequired      = errors.New("name is required")
	ErrIDManagedByServer = errors.New("ID is managed by the server")
)

func withConn[T any](ctx context.Context, f func(conn *pgxpool.Conn) (T, error)) (T, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	return f(conn)
}

type FieldsValsAware interface {
	Validate() error
	FieldsVals() []any
}

type Creatable interface {
	FieldsValsAware
	Generate()
}

// OrgOwned is implemented by resources that belong to an organization. The server
// stamps the owner (active org + creating user) on create, overriding any
// client-supplied values. customer_id is created_by metadata only. On update the owner
// is preserved from the existing row (see UpdateOwned) rather than trusted from the body.
type OrgOwned interface {
	SetOwner(orgID, customerID *uuid.UUID)
	Owner() (orgID, customerID *uuid.UUID)
}

type retriable interface {
	MaxAttempts() int
}

// Returning is implemented by entities whose CreateSQL and UpdateSQL end with a RETURNING
// clause for the columns the database fills in itself (DEFAULTs, triggers) — embedding
// Timestamps provides it for ReturningTimestamps. Create and Update scan those columns
// back, so the entity they return carries the stored values rather than Go zero values.
type Returning interface {
	ReturningPtrs() []any
}

// write runs an INSERT or UPDATE of t and reports how many rows it touched. For a
// Returning entity it scans the RETURNING columns of the (first) row into t.
func write(ctx context.Context, conn *pgxpool.Conn, sql string, t any, args ...any) (int64, error) {
	r, ok := t.(Returning)
	if !ok {
		tag, err := conn.Exec(ctx, sql, args...)
		return tag.RowsAffected(), err
	}
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		if n == 0 {
			if err := rows.Scan(r.ReturningPtrs()...); err != nil {
				return 0, err
			}
		}
		n++
	}
	return n, rows.Err()
}

func CreateFromReqBody[T Creatable](ctx context.Context, createSQL CreateSQL[T], body io.ReadCloser) (T, error) {
	content, err := io.ReadAll(body)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("failed to read request body: %w", err)
	}
	return Create(ctx, createSQL, content)
}

func Parse[T Creatable](ctx context.Context, content []byte) (T, error) {
	t := inst[T]()
	if err := json.Unmarshal(content, t); err != nil {
		return t, fmt.Errorf("%w: failed to unmarshal %T from JSON: %w", ErrInvalidInput, t, err)
	}
	if err := t.Validate(); err != nil {
		return t, fmt.Errorf("%w: %w", ErrValidation, err)
	}
	return t, nil
}

func Create[T Creatable](ctx context.Context, createSQL CreateSQL[T], content []byte) (T, error) {
	t, err := Parse[T](ctx, content)
	if err != nil {
		return t, err
	}
	return CreateRecord(ctx, createSQL, t, 0)
}

// CreateOwned parses the body, stamps the server-side owner (active org + creating
// user), then inserts. Used for org-owned resources so client-supplied owner fields
// cannot be trusted.
func CreateOwned[T interface {
	Creatable
	OrgOwned
}](ctx context.Context, createSQL CreateSQL[T], content []byte, orgID, customerID *uuid.UUID) (T, error) {
	t, err := Parse[T](ctx, content)
	if err != nil {
		return t, err
	}
	t.SetOwner(orgID, customerID)
	return CreateRecord(ctx, createSQL, t, 0)
}

func CreateRecord[T Creatable](ctx context.Context, createSQL CreateSQL[T], t T, generateFromIteration int) (T, error) {
	maxAttempts := 1
	if t, ok := any(t).(retriable); ok {
		maxAttempts = t.MaxAttempts()
	}

	return withConn(ctx, func(conn *pgxpool.Conn) (T, error) {
		for i := 0; i < maxAttempts; i++ {
			if i >= generateFromIteration {
				t.Generate()
			}
			if _, err := write(ctx, conn, string(createSQL), t, t.FieldsVals()...); err != nil {
				if isDuplicateKeyError(err) {
					continue // try again
				}
				return t, fmt.Errorf("failed to insert %T %v: %w", t, t, err)
			}

			return t, nil
		}

		return t, fmt.Errorf("%w: failed to create unique identifier for %T", ErrConflict, t)
	})
}

func isDuplicateKeyError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

type Identifiable[K any] interface {
	ParseID(string) (K, error)
}

type Retrievable[K any] interface {
	Identifiable[K]
	FieldsPtrs() []any
}

func inst[T any]() T {
	return reflect.New(reflect.TypeFor[T]().Elem()).Interface().(T)
}

// Retrieve fetches a record scoped by the authorization predicate. scope is bound
// as the last parameter of retrieveSQL's optional-filter clause
// (AND ($N IS NULL OR <col> = $N)): a nil scope (superadmin) disables the filter.
func Retrieve[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], id string, scope *uuid.UUID, transformer func(t T) (T, error)) (T, error) {
	return retrieve(ctx, retrieveSQL, id, transformer, []any{scope})
}

// RetrieveValue retrieves a record without authorization scoping (the public
// redirect path — keyed by short code, not owned). The optional args are
// substituted into the SQL via fmt.Sprintf (used by the redirect to inject the
// per-day/per-hour counter column names).
func RetrieveValue[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], idString string, args ...string) (T, error) {
	return retrieve(ctx, retrieveSQL, idString, func(t T) (T, error) { return t, nil }, nil, args...)
}

func retrieve[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], idString string, transformer func(t T) (T, error), scopeArgs []any, args ...string) (T, error) {
	t := inst[T]()
	id, err := t.ParseID(idString)
	if err != nil {
		return t, fmt.Errorf("%w: failed to parse %T ID %v: %w", ErrNotFound, t, idString, err)
	}

	return withConn(ctx, func(conn *pgxpool.Conn) (T, error) {
		var sql string
		if len(args) > 0 {
			anyArgs := make([]any, len(args))
			for i, v := range args {
				anyArgs[i] = v
			}
			sql = fmt.Sprintf(string(retrieveSQL), anyArgs...)
		} else {
			sql = string(retrieveSQL)
		}
		params := append([]any{id}, scopeArgs...)
		if err := conn.QueryRow(ctx, sql, params...).Scan(t.FieldsPtrs()...); err != nil {
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				return t, fmt.Errorf("%w: %T with id %v: %w", ErrNotFound, t, id, err)
			case errors.Is(err, pgx.ErrTooManyRows):
				return t, fmt.Errorf("%w: %T with id %v: %w", ErrConflict, t, id, err)
			default:
				return t, fmt.Errorf("failed to retrieve %T with id %v: %w", t, id, err)
			}
		}
		t, err = transformer(t)
		if err != nil {
			return t, fmt.Errorf("failed to transform row value %T: %w", t, err)
		}
		return t, nil
	})
}

type Updatable[K any] interface {
	Identifiable[K]
	FieldsValsAware
	WithID(K)
}

func UpdateFromReqBody[K any, T Updatable[K]](ctx context.Context, updateSQL UpdateSQL[T], idString string, body io.ReadCloser, scope *uuid.UUID, finalizer func(id K, t T) error) (T, error) {
	content, err := io.ReadAll(body)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("failed to read request body: %w", err)
	}
	return Update(ctx, updateSQL, idString, content, scope, finalizer)
}

// Update applies the change scoped by the authorization predicate. scope is bound
// as the last parameter of updateSQL's optional-filter clause; a nil scope
// (superadmin) disables the filter. A row that exists but is out of scope reports
// ErrNotFound (RowsAffected == 0) — we do not leak its existence.
func Update[K any, T Updatable[K]](ctx context.Context, updateSQL UpdateSQL[T], idString string, content []byte, scope *uuid.UUID, finalizer func(id K, t T) error) (T, error) {
	t := inst[T]()
	if err := json.Unmarshal(content, t); err != nil {
		return t, fmt.Errorf("%w: failed to unmarshal %T from JSON: %w", ErrInvalidInput, t, err)
	}
	if err := t.Validate(); err != nil {
		return t, fmt.Errorf("%w: %w", ErrValidation, err)
	}

	id, err := t.ParseID(idString)
	if err != nil {
		return t, fmt.Errorf("%w: failed to parse %T ID %v: %w", ErrNotFound, t, idString, err)
	}

	t.WithID(id)

	return withConn(ctx, func(conn *pgxpool.Conn) (T, error) {
		affected, err := write(ctx, conn, string(updateSQL), t, append(t.FieldsVals(), scope)...)
		switch {
		case err != nil:
			return t, fmt.Errorf("failed to update %T %v: %w", t, t, err)
		case affected == 0:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrNotFound, t, t, pgx.ErrNoRows)
		case affected > 1:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrConflict, t, t, pgx.ErrTooManyRows)
		}

		if err = finalizer(id, t); err != nil {
			return t, fmt.Errorf("failed to finalize updating of %T with id %v: %w", t, id, err)
		}

		return t, nil
	})
}

// Delete removes the record scoped by the authorization predicate. scope is bound
// as $2 in deleteSQL's optional-filter clause; a nil scope (superadmin) disables
// the filter. Out-of-scope rows report ErrNotFound rather than being deleted.
// UpdateOwned applies a content update to an org-owned resource while PRESERVING its
// owner (organization_id + customer_id) from the existing row — so a partial body cannot
// move the resource to another org or orphan it. It first retrieves the existing row
// (scoped), re-stamps that owner onto the parsed update, then writes.
func UpdateOwned[K any, T interface {
	Retrievable[K]
	Updatable[K]
	OrgOwned
}](ctx context.Context, retrieveSQL RetrieveSQL[T], updateSQL UpdateSQL[T], idString string, content []byte, scope *uuid.UUID, finalizer func(id K, t T) error) (T, error) {
	existing, err := Retrieve[K, T](ctx, retrieveSQL, idString, scope, func(t T) (T, error) { return t, nil })
	if err != nil {
		return existing, err
	}
	orgID, customerID := existing.Owner()

	t := inst[T]()
	if err := json.Unmarshal(content, t); err != nil {
		return t, fmt.Errorf("%w: failed to unmarshal %T from JSON: %w", ErrInvalidInput, t, err)
	}
	if err := t.Validate(); err != nil {
		return t, fmt.Errorf("%w: %w", ErrValidation, err)
	}
	id, err := t.ParseID(idString)
	if err != nil {
		return t, fmt.Errorf("%w: failed to parse %T ID %v: %w", ErrNotFound, t, idString, err)
	}
	t.WithID(id)
	t.SetOwner(orgID, customerID) // preserve the existing owner; never trust the body

	return withConn(ctx, func(conn *pgxpool.Conn) (T, error) {
		affected, err := write(ctx, conn, string(updateSQL), t, append(t.FieldsVals(), scope)...)
		switch {
		case err != nil:
			return t, fmt.Errorf("failed to update %T %v: %w", t, t, err)
		case affected == 0:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrNotFound, t, t, pgx.ErrNoRows)
		case affected > 1:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrConflict, t, t, pgx.ErrTooManyRows)
		}
		if err = finalizer(id, t); err != nil {
			return t, fmt.Errorf("failed to finalize updating of %T with id %v: %w", t, id, err)
		}
		return t, nil
	})
}

func Delete[K any, T Identifiable[K]](ctx context.Context, deleteSQL DeleteSQL[T], idString string, scope *uuid.UUID, finalizer func(id K) error) error {
	return deleteWith(ctx, deleteSQL, idString, finalizer, scope)
}

// DeleteScoped is Delete with a second optional-filter scope bound as $3 — e.g. an owner scope
// so a non-admin can only delete rows they created (customer_id = caller). A nil scope means
// "no filter" at that position (so an admin may delete any matching row in the org).
func DeleteScoped[K any, T Identifiable[K]](ctx context.Context, deleteSQL DeleteSQL[T], idString string, scope, ownerScope *uuid.UUID, finalizer func(id K) error) error {
	return deleteWith(ctx, deleteSQL, idString, finalizer, scope, ownerScope)
}

func deleteWith[K any, T Identifiable[K]](ctx context.Context, deleteSQL DeleteSQL[T], idString string, finalizer func(id K) error, scopes ...*uuid.UUID) error {
	var t T
	id, err := t.ParseID(idString) // it is OK if t is nil
	if err != nil {
		return fmt.Errorf("%w: failed to parse %T ID %v: %w", ErrNotFound, t, idString, err)
	}

	args := make([]any, 0, len(scopes)+1)
	args = append(args, id)
	for _, s := range scopes {
		args = append(args, s)
	}

	_, err = withConn(ctx, func(conn *pgxpool.Conn) (struct{}, error) {
		commandTag, err := conn.Exec(ctx, string(deleteSQL), args...)
		switch {
		case err != nil:
			return struct{}{}, fmt.Errorf("failed to delete %T with id %v: %w", t, id, err)
		case commandTag.RowsAffected() == 0:
			return struct{}{}, fmt.Errorf("%w: failed to delete %T with id %v: %w", ErrNotFound, t, id, pgx.ErrNoRows)
		case commandTag.RowsAffected() > 1:
			return struct{}{}, fmt.Errorf("%w: failed to delete %T with id %v: %w", ErrConflict, t, id, pgx.ErrTooManyRows)
		}

		if err = finalizer(id); err != nil {
			return struct{}{}, fmt.Errorf("failed to finalize deletion of %T with id %v: %w", t, id, err)
		}

		return struct{}{}, nil
	})
	return err
}

// List returns records scoped by the authorization predicate. scope is bound as
// $1 in listSQL's optional-filter clause (AND ($1 IS NULL OR <col> = $1)); a nil
// scope (superadmin) disables the filter and lists across all orgs.
func List[K any, T Retrievable[K]](ctx context.Context, listSQL ListSQL[T], scope *uuid.UUID, offset int, limit int, transformer func(t T) (T, error)) ([]T, error) {
	return withConn(ctx, func(conn *pgxpool.Conn) ([]T, error) {
		rows, err := conn.Query(ctx, string(listSQL), scope, offset, limit)
		if err != nil {
			return nil, fmt.Errorf("failed to execute list query for %T: %w", new(T), err)
		}
		defer rows.Close()

		ts := make([]T, 0)
		for rows.Next() {
			t := inst[T]()
			if err := rows.Scan(t.FieldsPtrs()...); err != nil {
				return ts, fmt.Errorf("failed to scan row to build the %T: %w", t, err)
			}
			t, err = transformer(t)
			if err != nil {
				return ts, fmt.Errorf("failed to transform row value %T: %w", t, err)
			}
			ts = append(ts, t)
		}

		return ts, nil
	})
}

func UUID() uuid.UUID {
	return uuid.Must(uuid.NewV1())
}

func ToUUID(s string) *uuid.UUID {
	if s == "" {
		return nil
	}
	id, err := uuid.FromString(s)
	if err != nil {
		return nil
	}
	return &id
}
