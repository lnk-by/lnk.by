package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"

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

type retriable interface {
	MaxAttempts() int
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
			if _, err := conn.Exec(ctx, string(createSQL), t.FieldsVals()...); err != nil {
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

func Retrieve[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], id string, transformer func(t T) (T, error)) (T, error) {
	return retrieve(ctx, retrieveSQL, id, transformer)
}

// RetrieveValue retrieves a record without a transformer. The optional args are
// substituted into the SQL via fmt.Sprintf (used by the redirect to inject the
// per-day/per-hour counter column names).
func RetrieveValue[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], idString string, args ...string) (T, error) {
	return retrieve(ctx, retrieveSQL, idString, func(t T) (T, error) { return t, nil }, args...)
}

func retrieve[K any, T Retrievable[K]](ctx context.Context, retrieveSQL RetrieveSQL[T], idString string, transformer func(t T) (T, error), args ...string) (T, error) {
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
		if err := conn.QueryRow(ctx, sql, id).Scan(t.FieldsPtrs()...); err != nil {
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

func UpdateFromReqBody[K any, T Updatable[K]](ctx context.Context, updateSQL UpdateSQL[T], idString string, body io.ReadCloser, finalizer func(id K, t T) error) (T, error) {
	content, err := io.ReadAll(body)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("failed to read request body: %w", err)
	}
	return Update(ctx, updateSQL, idString, content, finalizer)
}

func Update[K any, T Updatable[K]](ctx context.Context, updateSQL UpdateSQL[T], idString string, content []byte, finalizer func(id K, t T) error) (T, error) {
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
		commandTag, err := conn.Exec(ctx, string(updateSQL), t.FieldsVals()...)
		switch {
		case err != nil:
			return t, fmt.Errorf("failed to update %T %v: %w", t, t, err)
		case commandTag.RowsAffected() == 0:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrNotFound, t, t, pgx.ErrNoRows)
		case commandTag.RowsAffected() > 1:
			return t, fmt.Errorf("%w: failed to update %T %v: %w", ErrConflict, t, t, pgx.ErrTooManyRows)
		}

		if err = finalizer(id, t); err != nil {
			return t, fmt.Errorf("failed to finalize updating of %T with id %v: %w", t, id, err)
		}

		return t, nil
	})
}

func Delete[K any, T Identifiable[K]](ctx context.Context, deleteSQL DeleteSQL[T], idString string, finalizer func(id K) error) error {
	var t T
	id, err := t.ParseID(idString) // it is OK if t is nil
	if err != nil {
		return fmt.Errorf("%w: failed to parse %T ID %v: %w", ErrNotFound, t, idString, err)
	}

	_, err = withConn(ctx, func(conn *pgxpool.Conn) (struct{}, error) {
		commandTag, err := conn.Exec(ctx, string(deleteSQL), id)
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

func List[K any, T Retrievable[K]](ctx context.Context, listSQL ListSQL[T], userID *uuid.UUID, offset int, limit int, transformer func(t T) (T, error)) ([]T, error) {
	return withConn(ctx, func(conn *pgxpool.Conn) ([]T, error) {
		rows, err := conn.Query(ctx, string(listSQL), userID, offset, limit)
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

func GetUUIDFromAuthorization(authHeader string) *uuid.UUID {
	claims := getClaimsFromAuthorization(authHeader)
	if claims != nil {
		if subStr, ok := claims["sub"].(string); ok {
			return ToUUID(subStr)
		}
	}
	return nil
}

func getClaimsFromAuthorization(authHeader string) map[string]interface{} {
	var claims map[string]interface{}

	if authHeader != "" && strings.HasPrefix(authHeader, "Bearer ") {
		token := strings.TrimPrefix(authHeader, "Bearer ")
		parts := strings.Split(token, ".")
		if len(parts) == 3 {
			payloadSegment := parts[1]
			decoded, err := base64.RawURLEncoding.DecodeString(payloadSegment)
			if err != nil {
				slog.Error("Failed to decode JWT payload:", "error", err)
			} else {
				err = json.Unmarshal(decoded, &claims)
				if err != nil {
					slog.Error("failed to parse JWT claims", "error", err)
				}
			}
		} else {
			slog.Error("Invalid JWT format")
		}
	}
	return claims
}
