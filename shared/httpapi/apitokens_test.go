package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

func TestAPITokens(t *testing.T) {
	tables := []string{"customer", "organization", "membership", "platform_role", "shorturl", "api_token", "sealed_context"}
	testdb.WithTables(t, tables, func() {
		alice := login(t, "alice@api.test")
		org := createOrg(t, alice, "APICorp")
		root := login(t, "root@test.io")
		status, o := do(t, http.MethodPost, "/organizations", root, "", map[string]string{"name": "OtherCorp"})
		require.Equal(t, http.StatusCreated, status)
		other := o["id"].(string)

		// the free plan has no API access
		status, _ = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI"})
		assert.Equal(t, http.StatusForbidden, status)

		// with one token allowed: the secret is shown once, and the list shows only its first characters
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxApiTokens": 1})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI", "expiresIn": "never"})
		assert.Equal(t, http.StatusForbidden, status, "never is not among the free plan's lifetimes")
		status, _ = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI", "expiresIn": "5w"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, created := do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "CI", "expiresIn": "30D"})
		require.Equal(t, http.StatusCreated, status)
		tok := created["token"].(string)
		assert.True(t, strings.HasPrefix(tok, "lnk_"))
		assert.True(t, strings.HasPrefix(tok, created["prefix"].(string)))
		exp, err := time.Parse(time.RFC3339, created["expiresAt"].(string))
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now().Add(30*24*time.Hour), exp, time.Minute)
		status, _ = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "second"})
		assert.Equal(t, http.StatusForbidden, status, "over the plan's limit")
		status, list := do(t, http.MethodGet, "/apitokens", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), list["used"])
		assert.Equal(t, float64(1), list["limit"])
		assert.Equal(t, []any{"30d", "90d", "365d"}, list["lifetimes"])
		tokens := list["tokens"].([]any)
		require.Len(t, tokens, 1)
		assert.NotContains(t, tokens[0], "token")

		// the token works in its organization, with or without X-Org-Id
		status, su := do(t, http.MethodPost, "/shorturls", tok, "", map[string]string{"target": "https://example.com/api"})
		require.Equal(t, http.StatusCreated, status)
		assert.Equal(t, org, su["organizationId"])
		status, _ = do(t, http.MethodGet, "/shorturls/"+su["key"].(string), tok, org, nil)
		assert.Equal(t, http.StatusOK, status)

		// but not in another organization, not for account or token management, and not as an admin
		status, _ = do(t, http.MethodGet, "/shorturls", tok, other, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/apitokens", tok, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodGet, "/organizations/"+org+"/members", tok, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/auth/extension-token", tok, "", nil)
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, status)

		// alice is an admin, but her token has a member's rights: it can't change bob's link (her session can)
		bob := joinOrg(t, alice, org, "bob@api.test", "member")
		status, bobs := do(t, http.MethodPost, "/shorturls", bob, org, map[string]string{"target": "https://example.com/bob"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPut, "/shorturls/"+bobs["key"].(string), tok, "", map[string]string{"target": "https://example.com/taken", "status": "active"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/shorturls/"+bobs["key"].(string), alice, org, map[string]string{"target": "https://example.com/fixed", "status": "active"})
		assert.Equal(t, http.StatusOK, status)

		// an unknown token is refused
		status, _ = do(t, http.MethodGet, "/shorturls", "lnk_nope", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)

		// when the plan stops including the API, the token stops working
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxApiTokens": 0})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodGet, "/shorturls", tok, "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		// another member sees only their own tokens; deleting one revokes it at once
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxApiTokens": 5})
		require.Equal(t, http.StatusOK, status)
		id := created["id"].(string)
		status, _ = do(t, http.MethodDelete, "/apitokens/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodGet, "/shorturls", tok, "", nil)
		assert.Equal(t, http.StatusUnauthorized, status)
		status, _ = do(t, http.MethodDelete, "/apitokens/"+id, alice, org, nil)
		assert.Equal(t, http.StatusNotFound, status)

		// a trial: only hours, the first is the default, others are refused; a bad list is not saved
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"maxApiTokens": 5, "apiTokenTtls": "24H, 72h"})
		require.Equal(t, http.StatusOK, status)
		status, list = do(t, http.MethodGet, "/apitokens", alice, org, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, []any{"24h", "72h"}, list["lifetimes"])
		status, created = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "trial"})
		require.Equal(t, http.StatusCreated, status)
		exp, err = time.Parse(time.RFC3339, created["expiresAt"].(string))
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now().Add(24*time.Hour), exp, time.Minute)
		status, _ = do(t, http.MethodPost, "/apitokens", alice, org, map[string]any{"name": "long", "expiresIn": "30d"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{"apiTokenTtls": "forever"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = do(t, http.MethodPut, "/organizations/"+org+"/entitlement-override", root, "", map[string]any{})
		require.Equal(t, http.StatusOK, status)
	})
}
