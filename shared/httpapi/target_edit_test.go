package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// Changing a link's target runs the same rules as creating one (shorturl/screening.go): a script
// scheme is refused as unsafe and is a strike; a typo or an internal address is a 400 and isn't. A
// refused edit leaves the link pointing where it did.
func TestEditTargetFollowsTheTargetRules(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "blocked_attempt", "blocked_event", "platform_setting"}
	testdb.WithTables(t, tables, func() {
		t.Setenv("URL_INTERNAL_TARGETS", "")
		alice := login(t, "alice@targets.test")
		org := createOrg(t, alice, "TargetCo")
		const vetted = "https://example.com/vetted"
		status, link := do(t, http.MethodPost, "/shorturls", alice, org, map[string]any{"target": vetted})
		require.Equal(t, http.StatusCreated, status)
		key := link["key"].(string)
		edit := func(target string) int {
			status, _ := do(t, http.MethodPut, "/shorturls/"+key, alice, org, map[string]string{"target": target, "status": "active"})
			return status
		}
		strikes := func() int {
			return testdb.ScanInt(t, "SELECT blocked_attempts FROM customer WHERE email = 'alice@targets.test'")
		}

		for _, target := range []string{"example.com/no-scheme", "http://10.0.0.5/admin", "http://wiki", "https://example.123"} {
			assert.Equal(t, http.StatusBadRequest, edit(target), target)
		}
		assert.Zero(t, strikes(), "mistakes are not strikes")

		assert.Equal(t, http.StatusUnprocessableEntity, edit("javascript:alert(document.cookie)"))
		assert.Equal(t, 1, strikes(), "a script target is")

		status, got := do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, vetted, got["target"], "refused edits leave the target as it was")

		require.Equal(t, http.StatusOK, edit("https://example.org/moved"))
		_, got = do(t, http.MethodGet, "/shorturls/"+key, alice, org, nil)
		assert.Equal(t, "https://example.org/moved", got["target"])
	})
}
