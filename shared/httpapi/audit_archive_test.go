package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/audit"
	testdb "github.com/lnk.by/shared/test/db"
)

var auditArchiveTables = append(append([]string{}, auditTables...), "audit_archive")

// archivedMonth seeds June 2019 (2 platform-level entries, 3 of org) and archives it into a file store
// under dir. Returns the recorded files, platform file first.
func archivedMonth(t *testing.T, dir string, org uuid.UUID) []audit.ArchiveFile {
	t.Helper()
	ctx := context.Background()
	at := time.Date(2019, 6, 10, 12, 0, 0, 0, time.UTC)
	sys := &audit.Actor{Kind: audit.ActorSystem, System: "test"}
	for i, o := range []*uuid.UUID{nil, nil, &org, &org, &org} {
		audit.Log(ctx, audit.Entry{Action: "link.created", OrgID: o, OrgName: "Acme", ObjectLabel: "old-" + strconv.Itoa(i),
			OccurredAt: at.Add(time.Duration(i) * time.Minute), Actor: sys})
	}
	rep, err := audit.ArchiveExpired(ctx, audit.NewFileStore(dir), 13, time.Now())
	require.NoError(t, err)
	require.Equal(t, []string{"2019-06"}, rep.Archived)
	files, err := audit.ListArchives(ctx, nil)
	require.NoError(t, err)
	require.Len(t, files, 2)
	return files
}

type archiveList struct {
	Files      []audit.ArchiveFile `json:"files"`
	Configured bool                `json:"configured"`
}

func listArchives(t *testing.T, token, query string) (int, archiveList) {
	t.Helper()
	status, _, raw := doReq(t, http.MethodGet, "/audit/archives"+query, token, "", nil, nil)
	var out archiveList
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	}
	return status, out
}

func gunzipLines(t *testing.T, b []byte) []string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	raw, err := io.ReadAll(r)
	require.NoError(t, err)
	return strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

// The archive list: superadmin only, optionally one organization's files, and whether a store is configured.
func TestAuditArchiveList(t *testing.T) {
	testdb.WithTables(t, auditArchiveTables, func() {
		dir := t.TempDir()
		defer httpapi.SetAuditStoreForTest(audit.NewFileStore(dir), nil)()
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		dave := joinOrg(t, alice, org, "dave@audit.test", "member")
		root := login(t, "root@test.io")
		files := archivedMonth(t, dir, uuid.FromStringOrNil(org))

		status, all := listArchives(t, root, "")
		require.Equal(t, http.StatusOK, status)
		assert.True(t, all.Configured)
		require.Len(t, all.Files, 2)
		assert.Nil(t, all.Files[0].OrgID, "the platform file first")
		assert.Equal(t, "2019-06", all.Files[0].Month)
		assert.EqualValues(t, 5, all.Files[0].Entries)
		assert.EqualValues(t, 3, all.Files[1].Entries)
		assert.Equal(t, files[1].ID, all.Files[1].ID)
		assert.True(t, strings.HasPrefix(all.Files[0].Location, "file://"+dir), all.Files[0].Location)

		status, mine := listArchives(t, root, "?org="+org)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, mine.Files, 1)
		assert.Equal(t, org, mine.Files[0].OrgID.String())
		status, none := listArchives(t, root, "?org="+uuid.Must(uuid.NewV4()).String())
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, none.Files)
		assert.NotNil(t, none.Files, "an empty list, not null")
		status, _ = listArchives(t, root, "?org=not-a-uuid")
		assert.Equal(t, http.StatusBadRequest, status)

		// the archive is the platform's: not the org's admin (even for the org's own file), not a member
		for _, tok := range []string{alice, dave} {
			status, _ = listArchives(t, tok, "")
			assert.Equal(t, http.StatusForbidden, status)
			status, _ = listArchives(t, tok, "?org="+org)
			assert.Equal(t, http.StatusForbidden, status)
		}
		status, _ = listArchives(t, "", "")
		assert.Equal(t, http.StatusUnauthorized, status)

		// no store configured (or a broken AUDIT_ARCHIVE): still listed, flagged as not configured
		restore := httpapi.SetAuditStoreForTest(nil, nil)
		status, off := listArchives(t, root, "")
		restore()
		require.Equal(t, http.StatusOK, status)
		assert.False(t, off.Configured)
		assert.Len(t, off.Files, 2)
		restore = httpapi.SetAuditStoreForTest(nil, errors.New("bad AUDIT_ARCHIVE"))
		status, off = listArchives(t, root, "")
		restore()
		require.Equal(t, http.StatusOK, status)
		assert.False(t, off.Configured)
	})
}

// Downloading streams the stored gzip as is, with the recorded checksum, and records the download.
func TestAuditArchiveDownload(t *testing.T) {
	testdb.WithTables(t, auditArchiveTables, func() {
		dir := t.TempDir()
		store := audit.NewFileStore(dir)
		defer httpapi.SetAuditStoreForTest(store, nil)()
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		bob := login(t, "bob@audit.test")
		createOrg(t, bob, "Other")
		root := login(t, "root@test.io")
		files := archivedMonth(t, dir, uuid.FromStringOrNil(org))
		platform, orgFile := files[0], files[1]
		path := func(f audit.ArchiveFile) string { return "/audit/archives/" + f.ID.String() + "/download" }

		status, hdr, body := doReq(t, http.MethodGet, path(platform), root, "", nil, nil)
		require.Equal(t, http.StatusOK, status, string(body))
		assert.Equal(t, "application/gzip", hdr.Get("Content-Type"))
		assert.Equal(t, `attachment; filename="audit-2019-06.jsonl.gz"`, hdr.Get("Content-Disposition"))
		assert.Equal(t, strconv.FormatInt(platform.Bytes, 10), hdr.Get("Content-Length"))
		assert.EqualValues(t, platform.Bytes, len(body))
		sum := sha256.Sum256(body)
		assert.Equal(t, platform.SHA256, hex.EncodeToString(sum[:]))
		assert.Equal(t, platform.SHA256, hdr.Get("X-Checksum-Sha256"))
		onDisk, err := os.ReadFile(filepath.Join(dir, "2019", "06", "platform.jsonl.gz"))
		require.NoError(t, err)
		assert.Equal(t, onDisk, body, "the stored bytes, unchanged")
		lines := gunzipLines(t, body)
		require.Len(t, lines, 5)
		var first audit.Entry
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &first))
		assert.Equal(t, "old-0", first.ObjectLabel)
		require.NoError(t, audit.Verify(context.Background(), store, platform.Key(), platform.Entries, platform.SHA256))

		dl := auditEntries(t, "action=audit.archive_downloaded")
		require.Len(t, dl, 1)
		assert.Equal(t, platform.ID.String(), dl[0]["objectId"])
		assert.Equal(t, "2019-06", dl[0]["objectLabel"])
		assert.Equal(t, "root@test.io", dl[0]["actorEmail"])

		// an organization's copy is named after it
		status, hdr, body = doReq(t, http.MethodGet, path(orgFile), root, "", nil, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, `attachment; filename="audit-2019-06-org-`+org+`.jsonl.gz"`, hdr.Get("Content-Disposition"))
		assert.Len(t, gunzipLines(t, body), 3)
		assert.Equal(t, orgFile.SHA256, hdr.Get("X-Checksum-Sha256"))

		// nobody but a superadmin: not the org's own admin, not another org's admin
		for _, tok := range []string{alice, bob} {
			status, _, _ = doReq(t, http.MethodGet, path(orgFile), tok, "", nil, nil)
			assert.Equal(t, http.StatusForbidden, status)
			status, _, _ = doReq(t, http.MethodGet, path(platform), tok, "", nil, nil)
			assert.Equal(t, http.StatusForbidden, status)
		}
		status, _, _ = doReq(t, http.MethodGet, path(platform), "", "", nil, nil)
		assert.Equal(t, http.StatusUnauthorized, status)

		// unknown and malformed ids
		status, _, _ = doReq(t, http.MethodGet, "/audit/archives/"+uuid.Must(uuid.NewV4()).String()+"/download", root, "", nil, nil)
		assert.Equal(t, http.StatusNotFound, status)
		status, _, _ = doReq(t, http.MethodGet, "/audit/archives/nope/download", root, "", nil, nil)
		assert.Equal(t, http.StatusBadRequest, status)

		// no archive store on this server: 503
		restore := httpapi.SetAuditStoreForTest(nil, nil)
		status, _, _ = doReq(t, http.MethodGet, path(platform), root, "", nil, nil)
		restore()
		assert.Equal(t, http.StatusServiceUnavailable, status)
		restore = httpapi.SetAuditStoreForTest(nil, errors.New("bad AUDIT_ARCHIVE"))
		status, _, _ = doReq(t, http.MethodGet, path(platform), root, "", nil, nil)
		restore()
		assert.Equal(t, http.StatusServiceUnavailable, status)

		// the file was archived somewhere else than the configured store: 409, never another location's file
		restore = httpapi.SetAuditStoreForTest(audit.NewFileStore(t.TempDir()), nil)
		status, _, body = doReq(t, http.MethodGet, path(platform), root, "", nil, nil)
		restore()
		assert.Equal(t, http.StatusConflict, status)
		assert.Contains(t, string(body), platform.Location)

		// the file is gone from the store: 502
		require.NoError(t, os.Remove(filepath.Join(dir, "2019", "06", "platform.jsonl.gz")))
		status, _, _ = doReq(t, http.MethodGet, path(platform), root, "", nil, nil)
		assert.Equal(t, http.StatusBadGateway, status)
		assert.Len(t, auditEntries(t, "action=audit.archive_downloaded"), 2, "failed downloads are not recorded as downloads")
	})
}

// The from/to filters take a date (to is inclusive: up to the next midnight) or an RFC 3339 time.
func TestAuditViewTimeRange(t *testing.T) {
	testdb.WithTables(t, auditTables, func() {
		root := login(t, "root@test.io")
		day := time.Now().UTC().AddDate(0, 0, -3).Truncate(24 * time.Hour)
		sys := &audit.Actor{Kind: audit.ActorSystem, System: "test"}
		for _, at := range []time.Time{day.Add(-time.Hour), day.Add(time.Hour), day.Add(23 * time.Hour), day.Add(25 * time.Hour)} {
			audit.Log(context.Background(), audit.Entry{Action: "range.probe", ObjectLabel: at.Format(time.RFC3339), OccurredAt: at, Actor: sys})
		}
		d := day.Format("2006-01-02")
		assert.Len(t, auditEntries(t, "action=range.probe&from="+d+"&to="+d), 2, "the whole day, both ends")
		assert.Len(t, auditEntries(t, "action=range.probe&from="+d), 3)
		assert.Len(t, auditEntries(t, "action=range.probe&to="+d), 3)
		from := day.Add(2 * time.Hour).Format(time.RFC3339)
		es := auditEntries(t, "action=range.probe&from="+from+"&to="+day.Add(24*time.Hour).Format(time.RFC3339Nano))
		require.Len(t, es, 1)
		assert.Equal(t, day.Add(23*time.Hour).Format(time.RFC3339), es[0]["objectLabel"])

		for _, q := range []string{"from=yesterday", "to=2024-13-01"} {
			status, _, _ := doReq(t, http.MethodGet, "/audit?"+q, root, "", nil, nil)
			assert.Equal(t, http.StatusBadRequest, status, q)
		}
	})
}

// An organization's admins list and download their own organization's archived months, as far back as the
// plan's audit window reaches, with support staff masked as in the log view; superadmins get the file as is.
func TestOrgAuditArchives(t *testing.T) {
	testdb.WithTables(t, auditArchiveTables, func() {
		dir := t.TempDir()
		defer httpapi.SetAuditStoreForTest(audit.NewFileStore(dir), nil)()
		alice := login(t, "alice@audit.test")
		org := createOrg(t, alice, "Acme")
		dave := joinOrg(t, alice, org, "dave@audit.test", "member")
		bob := login(t, "bob@audit.test")
		other := createOrg(t, bob, "Other")
		root := login(t, "root@test.io")
		orgID := uuid.FromStringOrNil(org)
		staff := uuid.Must(uuid.NewV4())
		audit.Log(context.Background(), audit.Entry{Action: "link.updated", OrgID: &orgID, ObjectLabel: "by-support",
			OccurredAt: time.Date(2019, 6, 20, 9, 0, 0, 0, time.UTC),
			Actor:      &audit.Actor{Kind: audit.ActorSupport, UserID: &staff, Email: "staff@lnk.by"}, ClientIP: "198.51.100.9"})
		files := archivedMonth(t, dir, orgID)
		orgFile := files[1]
		list := func(tok, o string) (int, archiveList) {
			status, _, raw := doReq(t, http.MethodGet, "/organizations/"+o+"/audit/archives", tok, "", nil, nil)
			var out archiveList
			if status == http.StatusOK {
				require.NoError(t, json.Unmarshal(raw, &out), string(raw))
			}
			return status, out
		}
		download := func(tok, o string, f audit.ArchiveFile) (int, http.Header, []byte) {
			return doReq(t, http.MethodGet, "/organizations/"+o+"/audit/archives/"+f.ID.String()+"/download", tok, "", nil, nil)
		}
		window := func(days int) {
			status, _ := do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"auditDays": days})
			require.Equal(t, http.StatusOK, status)
		}

		// a 365-day window doesn't reach 2019: nothing listed, download refused
		window(365)
		status, l := list(alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Empty(t, l.Files)
		status, _, _ = download(alice, org, orgFile)
		assert.Equal(t, http.StatusForbidden, status)

		// unlimited: the org's own file only (never the platform file), support masked in the copy
		window(-1)
		status, l = list(alice, org)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, l.Files, 1)
		assert.Equal(t, orgFile.ID, l.Files[0].ID)
		status, hdr, body := download(alice, org, orgFile)
		require.Equal(t, http.StatusOK, status, string(body))
		assert.Empty(t, hdr.Get("X-Checksum-Sha256"), "a masked copy has no recorded checksum")
		lines := gunzipLines(t, body)
		require.Len(t, lines, 4)
		assert.NotContains(t, strings.Join(lines, "\n"), "staff@lnk.by")
		assert.NotContains(t, strings.Join(lines, "\n"), "198.51.100.9")
		assert.Contains(t, strings.Join(lines, "\n"), "by-support")
		status, _, _ = download(alice, org, files[0])
		assert.Equal(t, http.StatusNotFound, status, "the platform file is not the organization's")
		status, _, _ = download(alice, org, audit.ArchiveFile{ID: uuid.Must(uuid.NewV4())})
		assert.Equal(t, http.StatusNotFound, status)

		// a superadmin through the org route: the stored file, unchanged
		status, hdr, body = download(root, org, orgFile)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, orgFile.SHA256, hdr.Get("X-Checksum-Sha256"))
		assert.Contains(t, strings.Join(gunzipLines(t, body), "\n"), "staff@lnk.by")

		// not a member admin, not another organization's admin, not via another organization's route
		status, _ = list(dave, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = download(dave, org, orgFile)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = list(bob, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = download(bob, other, orgFile)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, status)

		dl := auditEntries(t, "action=audit.archive_downloaded")
		require.Len(t, dl, 2)
		assert.Equal(t, org, dl[0]["orgId"])
	})
}
