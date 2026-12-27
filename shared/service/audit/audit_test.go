package audit

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

func TestMain(m *testing.M) {
	os.Exit(func() int {
		stop := testdb.Start(context.Background())
		defer stop()
		return m.Run()
	}())
}

var tables = []string{"audit_log", "audit_archive", "customer", "organization", "membership"}

func exec(t *testing.T, sql string, args ...any) error {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	return err
}

func userCtx(id uuid.UUID, email string) context.Context {
	r := &Request{IP: "203.0.113.7", UserAgent: "test-agent", RequestID: "req-1"}
	r.SetActor(Actor{Kind: ActorUser, UserID: &id, Email: email})
	return WithRequest(context.Background(), r)
}

func newID() uuid.UUID { return uuid.Must(uuid.NewV4()) }

// The table refuses UPDATE and DELETE, even from plain SQL.
func TestAppendOnly(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		Log(userCtx(newID(), "a@x.io"), Entry{Action: "link.created", ObjectType: "link", ObjectID: "abc"})
		require.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))

		err := exec(t, "UPDATE audit_log SET action = 'x'")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "append-only")
		err = exec(t, "DELETE FROM audit_log")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "append-only")
		// the privileged flag allows only the email snapshots to change, never the facts
		err = exec(t, "BEGIN; SET LOCAL audit.privileged = 'on'; UPDATE audit_log SET action = 'x'; COMMIT")
		require.Error(t, err)
		_ = exec(t, "ROLLBACK")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'link.created'"))
	})
}

// A partition is created on demand for any month, and ahead by EnsurePartitions.
func TestPartitions(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		require.NoError(t, EnsurePartitions(ctx, 2))
		parts, err := Partitions(ctx)
		require.NoError(t, err)
		names := map[string]bool{}
		for _, p := range parts {
			names[p.Name] = true
		}
		cur := monthOf(time.Now())
		for i := 0; i < 3; i++ {
			m := cur.AddDate(0, i, 0)
			assert.True(t, names[fmt.Sprintf("audit_log_y%04dm%02d", m.Year(), int(m.Month()))], "month %s", m.Format("2006-01"))
		}

		old := time.Date(2019, 3, 15, 10, 0, 0, 0, time.UTC)
		Log(userCtx(newID(), "a@x.io"), Entry{Action: "link.created", OccurredAt: old})
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log_y2019m03"))
		require.NoError(t, exec(t, "DROP TABLE audit_log_y2019m03"))
		forgetPartition(old)
	})
}

// An entry written in the change's transaction rolls back with it.
func TestRecordInTransaction(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := userCtx(newID(), "a@x.io")
		conn, err := db.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()

		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, Record(ctx, tx, Entry{Action: "org.updated"}))
		require.NoError(t, tx.Rollback(ctx))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))

		tx, err = conn.Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, Record(ctx, tx, Entry{Action: "org.updated"}))
		require.NoError(t, tx.Commit(ctx))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))
		assert.Equal(t, 2, RequestFrom(ctx).Explicit(), "both attempts count; the middleware still records a failed request")
	})
}

// The context supplies actor, IP, user agent and request id; snapshots are filled from the DB.
func TestEntryContextAndSnapshots(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		org := newID()
		require.NoError(t, exec(t, "INSERT INTO organization (id, name, status) VALUES ($1, 'Acme', 'active')", org))
		uid := newID()
		require.NoError(t, exec(t, "INSERT INTO customer (id, email, name, status) VALUES ($1, 'db@x.io', 'D', 'active')", uid))
		r := &Request{IP: "2001:db8::1", UserAgent: "ua", RequestID: "r-9"}
		r.SetActor(Actor{Kind: ActorUser, UserID: &uid}) // no email in the token
		ctx := WithRequest(context.Background(), r)
		Log(ctx, Entry{Action: "campaign.created", OrgID: &org, ObjectType: "campaign", ObjectID: "c1", ObjectLabel: "Launch"})

		res, err := Query(context.Background(), Filter{}, Sort{Desc: true}, Page{})
		require.NoError(t, err)
		require.Len(t, res.Entries, 1)
		e := res.Entries[0]
		assert.Equal(t, "Acme", e.OrgName)
		assert.Equal(t, "db@x.io", e.ActorEmail)
		assert.Equal(t, ActorUser, e.ActorKind)
		assert.Equal(t, "2001:db8::1", e.ClientIP)
		assert.Equal(t, "ua", e.UserAgent)
		assert.Equal(t, "r-9", e.RequestID)
		assert.Equal(t, ResultSuccess, e.Result)
	})
}

// Actor kinds: API token, system, and support (a superadmin in an org they are not a member of).
func TestActorKinds(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		org, other := newID(), newID()
		uid := newID()
		require.NoError(t, exec(t, "INSERT INTO organization (id, name, status) VALUES ($1, 'Acme', 'active'), ($2, 'Other', 'active')", org, other))
		require.NoError(t, exec(t, "INSERT INTO customer (id, email, name, status) VALUES ($1, 'root@x.io', 'R', 'active')", uid))
		require.NoError(t, exec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'admin')", uid, org))

		sa := &Request{}
		sa.SetActor(Actor{Kind: ActorUser, UserID: &uid, Email: "root@x.io", Superadmin: true})
		ctx := WithRequest(context.Background(), sa)
		Log(ctx, Entry{Action: "link.updated", OrgID: &org})   // member there: a user
		Log(ctx, Entry{Action: "link.updated", OrgID: &other}) // not a member: support
		Log(ctx, Entry{Action: "plan.created"})                // platform level: a user

		tokID := newID()
		tr := &Request{}
		tr.SetActor(Actor{Kind: ActorAPIToken, UserID: &uid, Email: "root@x.io", TokenID: &tokID, TokenName: "ci"})
		Log(WithRequest(context.Background(), tr), Entry{Action: "link.created", OrgID: &org})
		Log(WithSystem(context.Background(), "billing.renewal"), Entry{Action: "plan.changed", OrgID: &org})

		kind := func(org uuid.UUID, kind ActorKind) int {
			return testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE org_id = $1 AND actor_kind = $2", org, string(kind))
		}
		assert.Equal(t, 1, kind(org, ActorUser))
		assert.Equal(t, 1, kind(other, ActorSupport))
		assert.Equal(t, 1, kind(org, ActorAPIToken))
		assert.Equal(t, 1, kind(org, ActorSystem))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE token_name = 'ci' AND token_id = $1", tokID))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE actor_system = 'billing.renewal'"))

		// the org's own view shows support as "lnk.by support": no identity, no IP
		res, err := Query(context.Background(), Filter{OrgID: &other}, Sort{}, Page{})
		require.NoError(t, err)
		require.Len(t, res.Entries, 1)
		e := res.Entries[0]
		MaskSupport(&e)
		assert.Nil(t, e.ActorID)
		assert.Empty(t, e.ActorEmail)
	})
}

func TestRedaction(t *testing.T) {
	type link struct {
		Key          string `json:"key"`
		Target       string `json:"target"`
		Password     string `json:"password"`
		WebhookToken string `json:"webhookToken"`
		UpdatedAt    string `json:"updatedAt"`
	}
	before := link{Key: "k", Target: "https://a.example", Password: "", UpdatedAt: "1"}
	after := link{Key: "k", Target: "https://b.example", Password: "hunter2", WebhookToken: "tok", UpdatedAt: "2"}
	d := Diff(before, after)
	assert.Equal(t, Change{Before: "https://a.example", After: "https://b.example"}, d["target"])
	assert.Equal(t, Change{Before: false, After: true, Note: "redacted"}, d["password"], "a password is recorded as set/unset only")
	assert.Equal(t, Change{Before: false, After: true, Note: "redacted"}, d["webhookToken"])
	assert.NotContains(t, d, "updatedAt")
	assert.NotContains(t, d, "key")

	// nested secrets, omitted content, explicit marks
	d = Diff(nil, map[string]any{
		"name":       "Form",
		"config":     map[string]any{"title": "x", "relay": map[string]any{"url": "https://h", "secret": "s3cr3t", "headers": map[string]any{"Authorization": "Bearer x"}}},
		"submission": map[string]any{"email": "visitor@x.io"},
		"note":       "free text",
	}, Secret("note"))
	raw := fmt.Sprint(d)
	for _, leaked := range []string{"s3cr3t", "Bearer x", "visitor@x.io", "free text"} {
		assert.NotContains(t, raw, leaked)
	}
	assert.Equal(t, "omitted", d["submission"].Note)
	assert.Equal(t, "redacted", d["note"].Note)
	assert.Equal(t, "Form", d["name"].After)

	d = Diff(map[string]any{"configuration": map[string]any{"a": 1}}, map[string]any{"configuration": map[string]any{"a": 2}}, Omit("configuration"))
	assert.Equal(t, Change{Note: "omitted"}, d["configuration"])

	assert.Nil(t, Diff(before, before))
	assert.True(t, IsSecret("password_hash"))
	assert.True(t, IsSecret("X-Api-Key"))
	assert.True(t, IsSecret("tokenHash"))
	assert.False(t, IsSecret("key"))
	assert.False(t, IsSecret("maxApiTokens"))
}

func seed(t *testing.T, ctx context.Context, n int, e Entry) {
	t.Helper()
	for i := 0; i < n; i++ {
		x := e
		x.ObjectID = fmt.Sprintf("%s-%d", e.ObjectID, i)
		Log(ctx, x)
	}
}

func TestQueryFiltersSortPaging(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		org := newID()
		require.NoError(t, exec(t, "INSERT INTO organization (id, name, status) VALUES ($1, 'Acme', 'active')", org))
		alice, bob := newID(), newID()
		base := time.Now().UTC().Add(-time.Hour)
		i := 0
		now = func() time.Time { i++; return base.Add(time.Duration(i) * time.Second) }
		defer func() { now = func() time.Time { return time.Now().UTC() } }()

		seed(t, userCtx(alice, "alice@x.io"), 5, Entry{Action: "link.created", OrgID: &org, ObjectType: "link", ObjectID: "l"})
		seed(t, userCtx(bob, "bob@x.io"), 3, Entry{Action: "member.added", OrgID: &org, ObjectType: "user", ObjectID: "u"})
		Log(userCtx(bob, "bob@x.io"), Entry{Action: "auth.login.failed", Result: ResultFailure, HTTPStatus: 401})
		ctx := context.Background()

		count := func(f Filter) int {
			res, err := Query(ctx, f, Sort{Desc: true}, Page{Limit: 100})
			require.NoError(t, err)
			return len(res.Entries)
		}
		assert.Equal(t, 9, count(Filter{}))
		assert.Equal(t, 8, count(Filter{OrgID: &org}))
		assert.Equal(t, 5, count(Filter{Actor: "ALICE"}))
		assert.Equal(t, 4, count(Filter{Actor: bob.String()}))
		assert.Equal(t, 3, count(Filter{Action: "member."}))
		assert.Equal(t, 3, count(Filter{ObjectType: "user"}))
		assert.Equal(t, 1, count(Filter{ObjectID: "l-2"}))
		assert.Equal(t, 1, count(Filter{Result: ResultFailure}))
		assert.Equal(t, 9, count(Filter{IP: "203.0.113.0/24"}))
		assert.Equal(t, 0, count(Filter{IP: "198.51.100.1"}))
		assert.Equal(t, 8, count(Filter{Org: "acm"}))
		cut := base.Add(6 * time.Second)
		assert.Equal(t, 4, count(Filter{From: &cut}))
		assert.Equal(t, 5, count(Filter{To: &cut}))
		assert.Equal(t, 4, count(Filter{NotBefore: &cut}), "the plan window cuts like From")
		_, err := Query(ctx, Filter{IP: "nope"}, Sort{}, Page{})
		require.Error(t, err)

		// keyset paging, newest first, no overlaps
		var seen []string
		cursor := ""
		for pages := 0; pages < 10; pages++ {
			res, err := Query(ctx, Filter{}, Sort{Desc: true}, Page{Limit: 4, Cursor: cursor})
			require.NoError(t, err)
			for _, e := range res.Entries {
				seen = append(seen, e.ID.String())
			}
			if res.NextCursor == "" {
				break
			}
			cursor = res.NextCursor
		}
		assert.Len(t, seen, 9)
		uniq := map[string]bool{}
		for _, s := range seen {
			uniq[s] = true
		}
		assert.Len(t, uniq, 9)

		// another column, offset paging
		res, err := Query(ctx, Filter{}, Sort{Column: "actor"}, Page{Limit: 5})
		require.NoError(t, err)
		assert.Equal(t, "alice@x.io", res.Entries[0].ActorEmail)
		assert.Equal(t, 5, res.NextOffset)
		res, err = Query(ctx, Filter{}, Sort{Column: "actor", Desc: true}, Page{Limit: 5})
		require.NoError(t, err)
		assert.Equal(t, "bob@x.io", res.Entries[0].ActorEmail)
		_, err = Query(ctx, Filter{}, Sort{Column: "actor"}, Page{Limit: 5, Offset: MaxOffset})
		require.Error(t, err)
		_, err = Query(ctx, Filter{}, Sort{Column: "nope"}, Page{})
		require.Error(t, err)

		// CSV
		var buf bytes.Buffer
		w, err := NewCSVWriter(&buf)
		require.NoError(t, err)
		require.NoError(t, Stream(ctx, Filter{Action: "link."}, Sort{}, w.Write))
		require.NoError(t, w.Flush())
		recs, err := csv.NewReader(&buf).ReadAll()
		require.NoError(t, err)
		assert.Len(t, recs, 6)
		assert.Equal(t, CSVHeader, recs[0])
	})
}

// ---- archive -------------------------------------------------------------------------------------------

// memStore is an in-memory Store that can be told to fail or to corrupt what it stores.
type memStore struct {
	mu      sync.Mutex
	files   map[string][]byte
	failPut bool
	corrupt bool
}

func newMemStore() *memStore { return &memStore{files: map[string][]byte{}} }

func (m *memStore) Put(_ context.Context, key string, body io.Reader, _ int64) error {
	if m.failPut {
		return errors.New("store is down")
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if m.corrupt && len(b) > 20 {
		b[len(b)-10] ^= 0xFF
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[key] = b
	return nil
}

func (m *memStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *memStore) Location(key string) string { return "mem://" + key }

func lines(t *testing.T, gz []byte) int {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(gz))
	require.NoError(t, err)
	b, err := io.ReadAll(r)
	require.NoError(t, err)
	return strings.Count(string(b), "\n")
}

// seedOldMonth puts entries into March 2020: 3 platform-level, 2 for org A, 1 for org B.
func seedOldMonth(t *testing.T) (uuid.UUID, uuid.UUID) {
	t.Helper()
	a, b := newID(), newID()
	at := time.Date(2020, 3, 10, 12, 0, 0, 0, time.UTC)
	ctx := userCtx(newID(), "u@x.io")
	for i, org := range []*uuid.UUID{nil, nil, nil, &a, &a, &b} {
		Log(ctx, Entry{Action: "link.created", OrgID: org, OrgName: "Org", OccurredAt: at.Add(time.Duration(i) * time.Minute)})
	}
	return a, b
}

func dropOldMonth(t *testing.T) {
	t.Helper()
	require.NoError(t, exec(t, "DROP TABLE audit_log_y2020m03"))
	forgetPartition(time.Date(2020, 3, 1, 0, 0, 0, 0, time.UTC))
}

func partitionExists(t *testing.T, name string) bool {
	return testdb.ScanInt(t, "SELECT count(*) FROM pg_class WHERE relname = $1", name) == 1
}

func TestArchiveWritesVerifiesRecordsDrops(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		a, b := seedOldMonth(t)
		Log(userCtx(newID(), "u@x.io"), Entry{Action: "link.created"}) // current month: kept
		store := newMemStore()

		rep, err := ArchiveExpired(ctx, store, 13, time.Now())
		require.NoError(t, err)
		assert.Equal(t, []string{"2020-03"}, rep.Archived)
		assert.Equal(t, 3, rep.Files)
		assert.False(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log"))

		assert.Equal(t, 6, lines(t, store.files["2020/03/platform.jsonl.gz"]))
		assert.Equal(t, 2, lines(t, store.files["2020/03/org-"+a.String()+".jsonl.gz"]))
		assert.Equal(t, 1, lines(t, store.files["2020/03/org-"+b.String()+".jsonl.gz"]))

		files, err := ListArchives(ctx, nil)
		require.NoError(t, err)
		require.Len(t, files, 3)
		assert.Nil(t, files[0].OrgID, "the platform file first")
		assert.EqualValues(t, 6, files[0].Entries)
		for _, f := range files {
			require.NoError(t, Verify(ctx, store, f.Key(), f.Entries, f.SHA256))
		}
		mine, err := ListArchives(ctx, &a)
		require.NoError(t, err)
		require.Len(t, mine, 1)
		assert.Equal(t, "mem://2020/03/org-"+a.String()+".jsonl.gz", mine[0].Location)

		// idempotent: running again finds nothing to do; re-archiving a recreated month replaces the records
		rep, err = ArchiveExpired(ctx, store, 13, time.Now())
		require.NoError(t, err)
		assert.Empty(t, rep.Archived)
		seedOldMonth(t)
		_, err = ArchiveExpired(ctx, store, 13, time.Now())
		require.NoError(t, err)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_archive WHERE org_id IS NULL"))
	})
}

func TestArchiveFailureKeepsPartition(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		seedOldMonth(t)

		down := newMemStore()
		down.failPut = true
		_, err := ArchiveExpired(ctx, down, 13, time.Now())
		require.Error(t, err)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_archive"))

		// the next run (store back) archives it
		rep, err := ArchiveExpired(ctx, newMemStore(), 13, time.Now())
		require.NoError(t, err)
		assert.Equal(t, []string{"2020-03"}, rep.Archived)
		assert.False(t, partitionExists(t, "audit_log_y2020m03"))
	})
}

func TestArchiveVerificationFailureKeepsPartition(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		seedOldMonth(t)
		bad := newMemStore()
		bad.corrupt = true
		rep, err := ArchiveExpired(ctx, bad, 13, time.Now())
		require.Error(t, err)
		assert.Equal(t, []string{"2020-03"}, rep.Failed)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_archive"))
		dropOldMonth(t)
	})
}

// Without AUDIT_ARCHIVE nothing is dropped.
func TestArchiveDisabledKeepsEverything(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		rep, err := ArchiveExpired(context.Background(), nil, 13, time.Now())
		require.NoError(t, err)
		assert.Empty(t, rep.Archived)
		assert.True(t, partitionExists(t, "audit_log_y2020m03"))
		dropOldMonth(t)
	})
}

func TestArchiveToFileStore(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := context.Background()
		seedOldMonth(t)
		dir := t.TempDir()
		store, err := ParseStore(ctx, "file://"+dir+"/")
		require.NoError(t, err)
		rep, err := ArchiveExpired(ctx, store, 1, time.Now())
		require.NoError(t, err)
		assert.Contains(t, rep.Archived, "2020-03")
		raw, err := os.ReadFile(filepath.Join(dir, "2020", "03", "platform.jsonl.gz"))
		require.NoError(t, err)
		assert.Equal(t, 6, lines(t, raw))
		files, err := ListArchives(ctx, nil)
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(files[0].Location, "file://"+dir))

		_, err = ParseStore(ctx, "file://relative/dir")
		require.Error(t, err)
		_, err = ParseStore(ctx, "ftp://x/")
		require.Error(t, err)
		s, err := ParseStore(ctx, "")
		require.NoError(t, err)
		assert.Nil(t, s)
	})
}

func TestPurgeDeletedOrgAfterGrace(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		ctx := userCtx(newID(), "u@x.io")
		gone, alive := newID(), newID()
		require.NoError(t, exec(t, "INSERT INTO organization (id, name, status) VALUES ($1, 'Alive', 'active')", alive))
		Log(ctx, Entry{Action: "link.created", OrgID: &gone, OrgName: "Gone"})
		Log(ctx, Entry{Action: "link.created", OrgID: &alive})
		Log(ctx, Entry{Action: "org.deleted", ObjectType: "organization", ObjectID: gone.String(), ObjectLabel: "Gone"})

		// within the grace period nothing goes
		orgs, _, err := PurgeDeletedOrgs(context.Background(), time.Now().Add(-90*24*time.Hour))
		require.NoError(t, err)
		assert.Zero(t, orgs)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE org_id = $1", gone))

		orgs, n, err := PurgeDeletedOrgs(context.Background(), time.Now().Add(time.Minute))
		require.NoError(t, err)
		assert.Equal(t, 1, orgs)
		assert.EqualValues(t, 1, n)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE org_id = $1", gone))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE org_id = $1", alive))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'org.deleted'"), "the org.deleted entry stays")
		// and the table is still append-only afterwards
		require.Error(t, exec(t, "DELETE FROM audit_log"))
	})
}

func TestAnonymizeDeletedUser(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		gone, kept := newID(), newID()
		require.NoError(t, exec(t, "INSERT INTO customer (id, email, name, status) VALUES ($1, 'kept@x.io', 'K', 'active')", kept))
		Log(userCtx(gone, "gone@x.io"), Entry{Action: "link.created"})
		Log(userCtx(kept, "kept@x.io"), Entry{Action: "member.added", ObjectType: "user", ObjectID: gone.String(), ObjectLabel: "gone@x.io"})
		Log(userCtx(kept, "kept@x.io"), Entry{Action: "user.deleted", ObjectType: "user", ObjectID: gone.String(), ObjectLabel: "gone@x.io"})

		n, err := AnonymizeDeletedUsers(context.Background(), time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Zero(t, n, "within the grace period")

		n, err = AnonymizeDeletedUsers(context.Background(), time.Now().Add(time.Minute))
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		label := DeletedUserLabel(gone)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE actor_email = 'gone@x.io' OR object_label = 'gone@x.io'"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE actor_email = $1", label))
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE object_label = $1", label))
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE actor_email = 'kept@x.io' OR actor_email = $1", label))
		assert.True(t, strings.HasPrefix(label, "deleted user #"))
	})
}

func TestJobRunsAllSteps(t *testing.T) {
	testdb.WithTables(t, tables, func() {
		seedOldMonth(t)
		store := newMemStore()
		rep, err := RunJob(context.Background(), Config{RetentionMonths: 13, DeletedOrgDays: 90, DeletedUserDays: 90, Store: store, AheadMonths: 2}, time.Now())
		require.NoError(t, err)
		assert.Equal(t, []string{"2020-03"}, rep.Archive.Archived)
	})
}
