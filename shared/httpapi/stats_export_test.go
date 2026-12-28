package httpapi_test

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

const utf8BOM = "\uFEFF"

// raw is do() returning the body bytes and content type instead of decoded JSON.
func raw(t *testing.T, path, token, orgID string) (int, string, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	if orgID != "" {
		req.Header.Set("X-Org-Id", orgID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), b
}

func parseCSV(t *testing.T, b []byte) [][]string {
	t.Helper()
	require.True(t, bytes.HasPrefix(b, []byte(utf8BOM)), "CSV starts with a UTF-8 BOM for Excel")
	recs, err := csv.NewReader(bytes.NewReader(b[len(utf8BOM):])).ReadAll()
	require.NoError(t, err)
	return recs
}

func TestStatsExport(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "campaign", "click_event"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@export.test")
		org := createOrg(t, alice, "ExportCorp")
		status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com/שלום"})
		require.Equal(t, http.StatusCreated, status)
		key := su["key"].(string)

		noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for _, ua := range []string{"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36", "Googlebot/2.1"} {
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/go/"+key+"?qr=flyer", nil)
			require.NoError(t, err)
			req.Header.Set("User-Agent", ua)
			resp, err := noFollow.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
		}

		// the free plan has totals only: the links table, without QR scans
		status, ctype, body := raw(t, "/stats/export?format=csv&table=links", alice, org)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "text/csv; charset=utf-8", ctype)
		recs := parseCSV(t, body)
		require.Len(t, recs, 2)
		assert.Equal(t, []string{"key", "target", "campaign", "status", "created_at", "clicks", "bots", "visitors", "returning"}, recs[0])
		assert.Equal(t, key, recs[1][0])
		assert.Equal(t, "https://example.com/שלום", recs[1][1])
		assert.Equal(t, []string{"2", "1"}, recs[1][5:7], "humans and bots apart")
		// the two people share an IP but not a device; the bot isn't a visitor
		assert.Equal(t, []string{"2", "0"}, recs[1][7:9], "visitors, returning")
		status, _, _ = raw(t, "/stats/export?format=csv&table=daily", alice, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = raw(t, "/stats/export?format=csv", alice, org)
		assert.Equal(t, http.StatusBadRequest, status, "CSV needs one table")
		status, _, _ = raw(t, "/stats/export?format=csv&table=nope", alice, org)
		assert.Equal(t, http.StatusBadRequest, status)
		status, _, _ = raw(t, "/stats/export?format=xml&table=links", alice, org)
		assert.Equal(t, http.StatusBadRequest, status)

		// JSON: every table the plan allows
		status, _, body = raw(t, "/stats/export?format=json", alice, org)
		require.Equal(t, http.StatusOK, status)
		var js map[string]any
		require.NoError(t, json.Unmarshal(body, &js), string(body))
		assert.Contains(t, js, "links")
		assert.NotContains(t, js, "daily")

		// another user can't export alice's org; only a superadmin gets the platform
		bob := login(t, "bob@export.test")
		status, _, _ = raw(t, "/stats/export?format=json", bob, org)
		assert.Equal(t, http.StatusForbidden, status)
		status, _, _ = raw(t, "/stats/export?format=json&platform=1", alice, org)
		assert.Equal(t, http.StatusForbidden, status)

		// the superadmin: every table, in JSON and as a ZIP of CSVs
		root := login(t, "root@test.io")
		status, _, body = raw(t, "/stats/export?format=json&platform=1", root, "")
		require.Equal(t, http.StatusOK, status)
		js = nil
		require.NoError(t, json.Unmarshal(body, &js), string(body))
		for _, tb := range []string{"links", "daily", "hourly", "breakdowns"} {
			assert.Contains(t, js, tb)
		}
		links := js["links"].([]any)
		require.Len(t, links, 1)
		assert.Equal(t, float64(2), links[0].(map[string]any)["qr_scans"])
		daily := js["daily"].([]any)
		require.Len(t, daily, 1)
		assert.Equal(t, float64(2), daily[0].(map[string]any)["clicks"])
		assert.NotContains(t, daily[0].(map[string]any), "qr_scans")
		assert.Equal(t, float64(2), daily[0].(map[string]any)["visitors"])
		assert.Equal(t, float64(0), daily[0].(map[string]any)["returning"])
		hourly := js["hourly"].([]any)
		require.Len(t, hourly, 1)
		assert.Equal(t, float64(2), hourly[0].(map[string]any)["qr_scans"], "QR scans per hour")
		assert.Equal(t, float64(2), hourly[0].(map[string]any)["visitors"])
		var devices []string
		for _, r := range js["breakdowns"].([]any) {
			if m := r.(map[string]any); m["dimension"] == "device" {
				devices = append(devices, m["value"].(string))
				assert.Equal(t, float64(1), m["visitors"], "one visitor per device")
			}
		}
		assert.ElementsMatch(t, []string{"mobile", "desktop"}, devices)

		status, ctype, body = raw(t, "/stats/export?format=zip", root, org)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "application/zip", ctype)
		zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		require.NoError(t, err)
		var names []string
		for _, f := range zr.File {
			names = append(names, f.Name)
			rc, err := f.Open()
			require.NoError(t, err)
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			recs := parseCSV(t, b)
			assert.GreaterOrEqual(t, len(recs), 2, f.Name)
			if f.Name == "hourly.csv" {
				assert.True(t, strings.HasSuffix(recs[1][0], ":00"), recs[1][0])
			}
		}
		assert.Equal(t, []string{"links.csv", "daily.csv", "hourly.csv", "breakdowns.csv"}, names)

		// the qrStats switch alone (still totals only): the links table gets QR scans, the summary the
		// QR breakdowns and nothing else
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"qrStats": true})
		require.Equal(t, http.StatusOK, status)
		status, _, body = raw(t, "/stats/export?format=csv&table=links", alice, org)
		require.Equal(t, http.StatusOK, status)
		recs = parseCSV(t, body)
		assert.Equal(t, []string{"qr_scans", "visitors", "returning"}, recs[0][len(recs[0])-3:])
		assert.Equal(t, "2", recs[1][len(recs[1])-3])
		status, _, body = raw(t, "/stats/summary", alice, org)
		require.Equal(t, http.StatusOK, status)
		var sum struct {
			Dims map[string]map[string]int `json:"dims"`
		}
		require.NoError(t, json.Unmarshal(body, &sum))
		assert.Equal(t, 2, sum.Dims["source"]["qr"])
		assert.NotContains(t, sum.Dims, "device")
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{})
		require.Equal(t, http.StatusOK, status)
	})
}
