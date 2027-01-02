package httpapi_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/shorturl"
	testdb "github.com/lnk.by/shared/test/db"
)

// TestShortURLImportRequests: request-level validation of POST /shorturls/import. Every call here is a
// dry run or rejected, so nothing is created (and no preview is fetched).
func TestShortURLImportRequests(t *testing.T) {
	testdb.WithTables(t, importTables, func() {
		alice := login(t, "alice@importreq.test")
		org := createOrg(t, alice, "ImportReq")
		csv := "target\nhttps://example.com/a\n"

		bad := func(path, ct, body, wantInBody string) {
			t.Helper()
			status, _, raw := doRaw(t, path, alice, org, ct, body)
			assert.Equal(t, http.StatusBadRequest, status, "%s %s: %s", path, ct, raw)
			assert.Contains(t, string(raw), wantInBody, path)
		}
		bad("/shorturls/import?dryRun=1&tz=Mars/Base", "text/csv", csv, "unknown time zone")
		bad("/shorturls/import?dryRun=1&campaignId=spring", "text/csv", csv, "campaignId must be a UUID")
		bad("/shorturls/import?dryRun=1", "application/json", `{"csv": `, "invalid JSON body")
		bad("/shorturls/import?dryRun=1", "text/csv", "", "empty")
		bad("/shorturls/import?dryRun=1", "text/csv", "\xef\xbb\xbf\n\n", "empty")
		bad("/shorturls/import?dryRun=1", "text/csv", "target\n", "no rows")
		// over the request cap (3 × the CSV cap) and over the CSV cap itself
		bad("/shorturls/import?dryRun=1", "text/csv", strings.Repeat("x", 3*shorturl.MaxImportBytes+1), "larger than")
		bad("/shorturls/import?dryRun=1", "text/plain", "target\nhttps://example.com/"+strings.Repeat("x", shorturl.MaxImportBytes)+"\n", "larger than")

		// multipart without a "file" field, and with a file over the cap
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		require.NoError(t, w.WriteField("csv", csv))
		require.NoError(t, w.Close())
		bad("/shorturls/import?dryRun=1", w.FormDataContentType(), buf.String(), `multipart field \"file\"`)
		status, body := doUpload(t, "/shorturls/import?dryRun=1", alice, org, "big.csv", []byte("target\n"+strings.Repeat("x", shorturl.MaxImportBytes+1)))
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, body["error"], "larger than")

		// dryRun accepts the usual truthy spellings; campaignId=none means no default campaign; a valid
		// tz is accepted; BOM + semicolons + aliases work end to end
		// the expiry must stay in the future, whenever the test runs
		expires := time.Now().AddDate(1, 0, 0).Format("2006-01-02") + " 10:00"
		for _, v := range []string{"1", "true", "YES", "on"} {
			status, _, raw := doRaw(t, "/shorturls/import?campaignId=none&tz=Europe/Berlin&dryRun="+v, alice, org, "text/csv",
				"\xef\xbb\xbfURL;Expires\nhttps://example.com/a;"+expires+"\n")
			require.Equal(t, http.StatusOK, status, "dryRun=%s: %s", v, raw)
			var res map[string]any
			require.NoError(t, json.Unmarshal(raw, &res))
			assert.Equal(t, true, res["dryRun"], v)
			assert.Equal(t, float64(1), res["ok"], v)
			assert.Equal(t, float64(0), res["created"], v)
		}
		// a dry run as CSV results
		status, ct, raw := doRaw(t, "/shorturls/import?dryRun=1&format=csv", alice, org, "text/csv", csv+"nope\n")
		require.Equal(t, http.StatusOK, status)
		assert.Contains(t, ct, "text/csv")
		assert.True(t, strings.HasPrefix(string(raw), "row,status,code,reason,target,key,shortUrl\n2,ok,,,https://example.com/a,,\n3,error,invalid_url,"), string(raw))

		// none of it created anything
		_, list := doListOrg(t, http.MethodGet, "/shorturls", alice, org)
		assert.Empty(t, list)

		// a superadmin acting without an org has no organization to import into
		root := login(t, "root@test.io")
		status, _, raw = doRaw(t, "/shorturls/import?dryRun=1", root, "", "text/csv", csv)
		assert.Equal(t, http.StatusForbidden, status, string(raw))
	})
}
