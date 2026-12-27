package httpapi_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

var importTables = []string{"customer", "organization", "membership", "platform_role", "campaign", "shorturl", "link_preview",
	"blocked_attempt", "api_token", "sealed_context", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}

// doRaw posts a raw body with a content type and returns status, content type and body.
func doRaw(t *testing.T, path, token, orgID, contentType, body string) (int, string, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", contentType)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if orgID != "" {
		req.Header.Set("X-Org-Id", orgID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), raw
}

func importRows(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, r := range body["rows"].([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

func TestShortURLImport(t *testing.T) {
	testdb.WithTables(t, importTables, func() {
		alice := login(t, "alice@import.test")
		org := createOrg(t, alice, "ImportCorp")
		setPlan(t, org, 1) // custom keys

		// the template is public CSV
		resp, err := http.Get(srv.URL + "/shorturls/import/template")
		require.NoError(t, err)
		tpl, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, resp.Header.Get("Content-Type"), "text/csv")
		assert.True(t, strings.HasPrefix(string(tpl), "target,key,campaign,"))

		csv := "Target;Key;Notes\nhttps://example.com/a;imp-a;x\nnope;;\nhttps://example.com/b;;\n"

		// authentication and an org are required
		status, _, _ := doRaw(t, "/shorturls/import?dryRun=1", "", "", "text/csv", csv)
		assert.Equal(t, http.StatusUnauthorized, status)

		// dry run (raw text/csv body): per-row results, the warning, nothing created
		status, _, raw := doRaw(t, "/shorturls/import?dryRun=1", alice, org, "text/csv", csv)
		require.Equal(t, http.StatusOK, status, string(raw))
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		assert.Equal(t, true, body["dryRun"])
		assert.Equal(t, float64(3), body["total"])
		assert.Equal(t, float64(2), body["ok"])
		assert.Equal(t, float64(1), body["failed"])
		assert.Equal(t, []any{`column "Notes" is not supported and was ignored`}, body["warnings"])
		rows := importRows(t, body)
		assert.Equal(t, "invalid_url", rows[1]["code"])
		assert.Equal(t, float64(3), rows[1]["row"])
		_, list := doListOrg(t, http.MethodGet, "/shorturls", alice, org)
		assert.Empty(t, list)

		// the real import (multipart upload): 201, created rows carry their short URL
		status, body = doUpload(t, "/shorturls/import", alice, org, "links.csv", []byte(csv))
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, float64(2), body["created"])
		rows = importRows(t, body)
		assert.Equal(t, "created", rows[0]["status"])
		assert.True(t, strings.HasSuffix(rows[0]["shortUrl"].(string), "/go/imp-a"), rows[0]["shortUrl"])
		assert.Equal(t, org, rows[0]["link"].(map[string]any)["organizationId"])
		_, list = doListOrg(t, http.MethodGet, "/shorturls", alice, org)
		assert.Len(t, list, 2)

		// a retry (JSON body) reports the keyed row as existing; results as CSV
		jsonBody, _ := json.Marshal(map[string]string{"csv": "target,key\nhttps://example.com/a,imp-a\n=cmd,\n"})
		status, ct, raw := doRaw(t, "/shorturls/import?format=csv", alice, org, "application/json", string(jsonBody))
		require.Equal(t, http.StatusOK, status, string(raw))
		assert.Contains(t, ct, "text/csv")
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		require.Len(t, lines, 3)
		assert.Equal(t, "row,status,code,reason,target,key,shortUrl", lines[0])
		assert.True(t, strings.HasPrefix(lines[1], "2,exists,,already exists,https://example.com/a,imp-a,"), lines[1])
		assert.Contains(t, lines[2], ",'=cmd,", "formula-like cells are neutralized")

		// a broken file is a 400 with the reason; an unknown default campaign a 404
		status, _, raw = doRaw(t, "/shorturls/import", alice, org, "text/csv", "key\nabc\n")
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, string(raw), "target")
		status, _, _ = doRaw(t, "/shorturls/import?campaignId=00000000-0000-0000-0000-000000000001", alice, org, "text/csv", csv)
		assert.Equal(t, http.StatusNotFound, status)

		// usable with an API token (no X-Org-Id needed)
		root := login(t, "root@test.io")
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxApiTokens": 1})
		require.Equal(t, http.StatusOK, status)
		status, tok := do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI", "expiresIn": "30d"})
		require.Equal(t, http.StatusCreated, status)
		status, _, raw = doRaw(t, "/shorturls/import", tok["token"].(string), "", "text/csv", "target\nhttps://example.com/token\n")
		require.Equal(t, http.StatusCreated, status, string(raw))
	})
}
