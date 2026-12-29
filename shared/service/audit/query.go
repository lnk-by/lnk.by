package audit

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
)

// Filter selects entries. Empty fields don't filter. Text filters match case-insensitively: Actor matches the
// actor's email (substring) or id, Action is a prefix ("member." finds every member action), ObjectID and
// RequestID are exact, IP is an address or a CIDR range.
type Filter struct {
	OrgID      *uuid.UUID // only this organization's entries
	From, To   *time.Time // occurred_at in [From, To)
	NotBefore  *time.Time // the plan window (org admins); combined with From
	Actor      string
	ActorKind  string
	Action     string
	ObjectType string
	ObjectID   string
	Object     string // object label (substring)
	Result     string
	IP         string
	RequestID  string
	Org        string // organization name (substring) or id — superadmin view
	// Masked: the organization's own view, where support staff are anonymous (MaskSupport): the actor and
	// IP filters don't match support entries, and sorting by actor or IP treats them as empty.
	Masked bool
}

// Sortable columns (API names → SQL).
var sortColumns = map[string]string{
	"occurredAt":  "occurred_at",
	"org":         "org_name",
	"actor":       "actor_email",
	"actorKind":   "actor_kind",
	"action":      "action",
	"objectType":  "object_type",
	"objectId":    "object_id",
	"objectLabel": "object_label",
	"result":      "result",
	"httpStatus":  "http_status",
	"clientIp":    "client_ip",
}

// SortColumns lists the columns Query sorts by.
func SortColumns() []string {
	out := make([]string, 0, len(sortColumns))
	for k := range sortColumns {
		out = append(out, k)
	}
	return out
}

// Sort orders the result; the default is newest first.
type Sort struct {
	Column string
	Desc   bool
}

// MaxOffset caps offset paging (used for every sort except the default time order, which pages by cursor):
// deep pages of a non-indexed sort would scan the table. Narrow the filter instead.
const MaxOffset = 10000

// MaxLimit caps a page.
const MaxLimit = 500

// Page is either a cursor (time order) or an offset (other orders).
type Page struct {
	Limit  int
	Cursor string
	Offset int
}

// Result is one page.
type Result struct {
	Entries    []Entry `json:"entries"`
	NextCursor string  `json:"nextCursor,omitempty"` // time order: pass back as cursor for the next page
	NextOffset int     `json:"nextOffset,omitempty"` // other orders: the next offset (0 = no more)
}

const selectCols = `id, occurred_at, org_id, COALESCE(org_name, ''), actor_kind, actor_id, COALESCE(actor_email, ''), token_id,
	COALESCE(token_name, ''), COALESCE(actor_system, ''), action, COALESCE(object_type, ''), COALESCE(object_id, ''),
	COALESCE(object_label, ''), changes, result, COALESCE(http_status, 0), COALESCE(route, ''), COALESCE(host(client_ip), ''),
	COALESCE(user_agent, ''), COALESCE(request_id, '')`

func scanEntry(row pgx.Row) (Entry, error) {
	var e Entry
	var changes []byte
	var kind string
	var status int16
	err := row.Scan(&e.ID, &e.OccurredAt, &e.OrgID, &e.OrgName, &kind, &e.ActorID, &e.ActorEmail, &e.TokenID, &e.TokenName,
		&e.ActorSystem, &e.Action, &e.ObjectType, &e.ObjectID, &e.ObjectLabel, &changes, &e.Result, &status, &e.Route,
		&e.ClientIP, &e.UserAgent, &e.RequestID)
	if err != nil {
		return e, err
	}
	e.OccurredAt = e.OccurredAt.UTC() // API, CSV and archives speak UTC
	e.ActorKind = ActorKind(kind)
	e.HTTPStatus = int(status)
	if len(changes) > 0 {
		_ = json.Unmarshal(changes, &e.Changes)
	}
	return e, nil
}

// where builds the WHERE clause and its arguments.
func (f Filter) where() (string, []any, error) {
	conds := []string{"TRUE"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	if f.OrgID != nil {
		add("org_id = $?", *f.OrgID)
	}
	from := f.From
	if f.NotBefore != nil && (from == nil || from.Before(*f.NotBefore)) {
		from = f.NotBefore
	}
	if from != nil {
		add("occurred_at >= $?", *from)
	}
	if f.To != nil {
		add("occurred_at < $?", *f.To)
	}
	if s := strings.TrimSpace(f.Actor); s != "" {
		if id, err := uuid.FromString(s); err == nil {
			add("actor_id = $?", id)
		} else {
			add("(actor_email ILIKE '%' || $? || '%' OR token_name ILIKE '%' || $?::text || '%' OR actor_system ILIKE '%' || $?::text || '%')", likeEscape(s))
		}
		if f.Masked {
			add("actor_kind <> $?", string(ActorSupport))
		}
	}
	if s := strings.TrimSpace(f.ActorKind); s != "" {
		add("actor_kind = $?", s)
	}
	if s := strings.TrimSpace(f.Action); s != "" {
		add("action LIKE $? || '%'", likeEscape(strings.ToLower(s)))
	}
	if s := strings.TrimSpace(f.ObjectType); s != "" {
		add("object_type = $?", s)
	}
	if s := strings.TrimSpace(f.ObjectID); s != "" {
		add("object_id = $?", s)
	}
	if s := strings.TrimSpace(f.Object); s != "" {
		add("object_label ILIKE '%' || $? || '%'", likeEscape(s))
	}
	if s := strings.TrimSpace(f.Result); s != "" {
		add("result = $?", s)
	}
	if s := strings.TrimSpace(f.IP); s != "" {
		if f.Masked {
			add("actor_kind <> $?", string(ActorSupport))
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			add("client_ip <<= $?::inet", p.String())
		} else if a, err := netip.ParseAddr(s); err == nil {
			add("client_ip = $?::inet", a.String())
		} else {
			return "", nil, fmt.Errorf("%w: %q is not an IP address or range", service.ErrValidation, s)
		}
	}
	if s := strings.TrimSpace(f.RequestID); s != "" {
		add("request_id = $?", s)
	}
	if s := strings.TrimSpace(f.Org); s != "" {
		if id, err := uuid.FromString(s); err == nil {
			add("org_id = $?", id)
		} else {
			add("org_name ILIKE '%' || $? || '%'", likeEscape(s))
		}
	}
	return strings.Join(conds, " AND "), args, nil
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s)
}

func (s Sort) orderBy(masked bool) (string, error) {
	col := "occurred_at"
	if s.Column != "" {
		c, ok := sortColumns[s.Column]
		if !ok {
			return "", fmt.Errorf("%w: can't sort by %q", service.ErrValidation, s.Column)
		}
		col = c
		if masked && (c == "actor_email" || c == "client_ip") {
			col = "(CASE WHEN actor_kind = 'support' THEN NULL ELSE " + c + " END)"
		}
	}
	dir := "ASC"
	if s.Desc {
		dir = "DESC"
	}
	if col == "occurred_at" {
		return "occurred_at " + dir + ", id " + dir, nil
	}
	return col + " " + dir + " NULLS LAST, occurred_at DESC, id DESC", nil
}

func (s Sort) byTime() bool { return s.Column == "" || s.Column == "occurredAt" }

type cursor struct {
	At time.Time `json:"t"`
	ID uuid.UUID `json:"i"`
}

func encodeCursor(e Entry) string {
	raw, _ := json.Marshal(cursor{e.OccurredAt, e.ID})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s string) (cursor, error) {
	var c cursor
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return c, fmt.Errorf("%w: invalid cursor", service.ErrValidation)
	}
	return c, nil
}

// Query returns one page of entries.
func Query(ctx context.Context, f Filter, s Sort, p Page) (Result, error) {
	if p.Limit <= 0 || p.Limit > MaxLimit {
		p.Limit = 100
	}
	where, args, err := f.where()
	if err != nil {
		return Result{}, err
	}
	order, err := s.orderBy(f.Masked)
	if err != nil {
		return Result{}, err
	}
	tail := ""
	if s.byTime() {
		if p.Cursor != "" {
			c, err := decodeCursor(p.Cursor)
			if err != nil {
				return Result{}, err
			}
			op := ">"
			if s.Desc {
				op = "<"
			}
			args = append(args, c.At, c.ID)
			where += fmt.Sprintf(" AND (occurred_at, id) %s ($%d, $%d)", op, len(args)-1, len(args))
		}
	} else {
		if p.Offset < 0 || p.Offset+p.Limit > MaxOffset {
			return Result{}, fmt.Errorf("%w: paging past %d entries in this order; narrow the filter or sort by time", service.ErrValidation, MaxOffset)
		}
		tail = fmt.Sprintf(" OFFSET %d", p.Offset)
	}
	sql := fmt.Sprintf("SELECT %s FROM audit_log WHERE %s ORDER BY %s LIMIT %d%s", selectCols, where, order, p.Limit+1, tail)

	conn, err := db.Get(ctx)
	if err != nil {
		return Result{}, err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return Result{}, fmt.Errorf("failed to query the audit log: %w", err)
	}
	defer rows.Close()
	out := Result{Entries: []Entry{}}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return Result{}, err
		}
		out.Entries = append(out.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return Result{}, err
	}
	if len(out.Entries) > p.Limit {
		out.Entries = out.Entries[:p.Limit]
		if s.byTime() {
			out.NextCursor = encodeCursor(out.Entries[len(out.Entries)-1])
		} else if next := p.Offset + p.Limit; next < MaxOffset {
			out.NextOffset = next
		}
	}
	return out, nil
}

// Stream calls fn for every entry the filter selects, in order, without paging (for exports).
func Stream(ctx context.Context, f Filter, s Sort, fn func(Entry) error) error {
	where, args, err := f.where()
	if err != nil {
		return err
	}
	order, err := s.orderBy(f.Masked)
	if err != nil {
		return err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, fmt.Sprintf("SELECT %s FROM audit_log WHERE %s ORDER BY %s", selectCols, where, order), args...)
	if err != nil {
		return fmt.Errorf("failed to query the audit log: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// CSVHeader is the export's header row.
var CSVHeader = []string{"occurred_at", "org_id", "org_name", "actor_kind", "actor_id", "actor_email", "token_name", "actor_system",
	"action", "object_type", "object_id", "object_label", "result", "http_status", "route", "client_ip", "user_agent", "request_id", "changes"}

// CSVWriter writes entries as CSV rows.
type CSVWriter struct{ w *csv.Writer }

// NewCSVWriter starts an export, writing the header.
func NewCSVWriter(w io.Writer) (*CSVWriter, error) {
	cw := &CSVWriter{w: csv.NewWriter(w)}
	return cw, cw.w.Write(CSVHeader)
}

// Write adds one entry.
func (c *CSVWriter) Write(e Entry) error {
	changes := ""
	if len(e.Changes) > 0 {
		raw, _ := json.Marshal(e.Changes)
		changes = string(raw)
	}
	id := func(u *uuid.UUID) string {
		if u == nil {
			return ""
		}
		return u.String()
	}
	status := ""
	if e.HTTPStatus != 0 {
		status = strconv.Itoa(e.HTTPStatus)
	}
	return c.w.Write([]string{e.OccurredAt.UTC().Format(time.RFC3339Nano), id(e.OrgID), csvSafe(e.OrgName), string(e.ActorKind),
		id(e.ActorID), csvSafe(e.ActorEmail), csvSafe(e.TokenName), e.ActorSystem, e.Action, e.ObjectType, csvSafe(e.ObjectID),
		csvSafe(e.ObjectLabel), e.Result, status, e.Route, e.ClientIP, csvSafe(e.UserAgent), e.RequestID, changes})
}

// Flush finishes the export.
func (c *CSVWriter) Flush() error {
	c.w.Flush()
	return c.w.Error()
}

// csvSafe defuses spreadsheet formula injection in user-controlled text.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// MaskSupport hides a support actor's identity (and where they connected from) from an org's own view: the
// organization sees "lnk.by support".
func MaskSupport(e *Entry) {
	if e.ActorKind != ActorSupport {
		return
	}
	e.ActorID, e.ActorEmail, e.ClientIP, e.UserAgent = nil, "", "", ""
}

// CopyMasked copies an archive file (gzip JSON Lines of entries) from r to w with MaskSupport applied to
// every entry: the copy an organization's admin downloads.
func CopyMasked(w io.Writer, r io.Reader) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("archive file is not gzip: %w", err)
	}
	defer func() { _ = zr.Close() }()
	zw := gzip.NewWriter(w)
	dec, enc := json.NewDecoder(zr), json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	for {
		var e Entry
		if err := dec.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("archive file is not JSON Lines: %w", err)
		}
		MaskSupport(&e)
		if err := enc.Encode(e); err != nil {
			return err
		}
	}
	return zw.Close()
}

// ErrNoAccess is returned when the plan gives no audit view.
var ErrNoAccess = errors.New("the audit log is not included in this organization's plan")

// Validate checks a filter and sort before an export starts streaming (afterwards errors can't change the
// response status).
func Validate(f Filter, s Sort) error {
	if _, _, err := f.where(); err != nil {
		return err
	}
	_, err := s.orderBy(f.Masked)
	return err
}
