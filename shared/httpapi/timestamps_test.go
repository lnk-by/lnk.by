package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/lnk.by/shared/service/landingpage"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The created/updated times (and a campaign's validity window) are filled in by the database. The
// create and update responses must carry the stored values — the web app adds the created row
// straight from the POST response — not zero times ("0001-01-01T00:00:00Z", shown as 1/1/1).
func TestWriteResponsesCarryStoredTimestamps(t *testing.T) {
	prev := landingpage.SetStore(landingpage.NewFileStore(t.TempDir()))
	defer landingpage.SetStore(prev)

	tables := []string{"customer", "organization", "membership", "platform_role", "campaign", "landingpage", "shorturl", "link_preview"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@stamps.test")
		org := createOrg(t, alice, "StampCorp")
		root := login(t, "root@test.io")

		// fresh asserts a create response carries real, current times, equal to what a later read returns,
		// and returns that read for an update.
		fresh := func(t *testing.T, path, token, orgID string, created map[string]any, fields ...string) map[string]any {
			t.Helper()
			for _, f := range append([]string{"createdAt", "updatedAt"}, fields...) {
				assert.NotEqual(t, "0001-01-01T00:00:00Z", created[f], f)
			}
			at, err := time.Parse(time.RFC3339Nano, created["createdAt"].(string))
			require.NoError(t, err)
			assert.WithinDuration(t, time.Now(), at, time.Minute)

			status, got := do(t, http.MethodGet, path, token, orgID, nil)
			require.Equal(t, http.StatusOK, status)
			for _, f := range append([]string{"createdAt", "updatedAt"}, fields...) {
				assert.Equal(t, got[f], created[f], f)
			}
			return got
		}
		// updated asserts an update response keeps the creation time and carries the stored update time.
		updated := func(t *testing.T, path, token, orgID string, before, upd map[string]any) {
			t.Helper()
			assert.Equal(t, before["createdAt"], upd["createdAt"])
			status, got := do(t, http.MethodGet, path, token, orgID, nil)
			require.Equal(t, http.StatusOK, status)
			assert.Equal(t, got["updatedAt"], upd["updatedAt"])
			assert.NotEqual(t, "0001-01-01T00:00:00Z", upd["updatedAt"])
		}

		t.Run("short URL", func(t *testing.T) {
			status, su := do(t, http.MethodPost, "/shorturls", alice, org, map[string]string{"target": "https://example.com/stamps"})
			require.Equal(t, http.StatusCreated, status)
			path := "/shorturls/" + su["key"].(string)
			got := fresh(t, path, alice, org, su)

			got["target"] = "https://example.com/stamps2"
			delete(got, "hasPassword")
			status, upd := do(t, http.MethodPut, path, alice, org, got)
			require.Equal(t, http.StatusOK, status)
			updated(t, path, alice, org, got, upd)
		})

		t.Run("anonymous short URL", func(t *testing.T) {
			status, su := do(t, http.MethodPost, "/shorturls", "", "", map[string]string{"target": "https://example.com/anon"})
			require.Equal(t, http.StatusCreated, status)
			assert.NotEqual(t, "0001-01-01T00:00:00Z", su["createdAt"])
		})

		t.Run("campaign", func(t *testing.T) {
			status, camp := do(t, http.MethodPost, "/campaigns", alice, org, map[string]string{"name": "Stamped"})
			require.Equal(t, http.StatusCreated, status)
			path := "/campaigns/" + camp["id"].(string)
			got := fresh(t, path, alice, org, camp, "validFrom", "validUntil")

			status, upd := do(t, http.MethodPut, path, alice, org, map[string]string{"name": "Renamed", "status": "active"})
			require.Equal(t, http.StatusOK, status)
			updated(t, path, alice, org, got, upd)
			assert.Equal(t, got["validFrom"], upd["validFrom"])
		})

		t.Run("landing page", func(t *testing.T) {
			status, page := do(t, http.MethodPost, "/landingpages", alice, org, map[string]any{"name": "Stamped", "template": "landing", "configuration": map[string]any{"headline": "Hi"}})
			require.Equal(t, http.StatusCreated, status)
			path := "/landingpages/" + page["id"].(string)
			got := fresh(t, path, alice, org, page)

			body := map[string]any{"name": "Restamped", "template": got["template"], "configuration": got["configuration"]}
			status, upd := do(t, http.MethodPut, path, alice, org, body)
			require.Equal(t, http.StatusOK, status)
			updated(t, path, alice, org, got, upd)
		})

		t.Run("organization", func(t *testing.T) {
			status, o := do(t, http.MethodPost, "/organizations", root, "", map[string]string{"name": "StampOrg"})
			require.Equal(t, http.StatusCreated, status)
			path := "/organizations/" + o["id"].(string)
			got := fresh(t, path, root, "", o)

			status, upd := do(t, http.MethodPut, path, root, "", map[string]string{"name": "StampOrg2", "status": "active"})
			require.Equal(t, http.StatusOK, status)
			updated(t, path, root, "", got, upd)
		})
	})
}
