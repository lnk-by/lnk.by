package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

func TestExtensionToken(t *testing.T) {
	testdb.WithTables(t, []string{"customer", "organization", "membership", "platform_role"}, func() {
		status, _ := do(t, http.MethodPost, "/auth/extension-token", "", "", nil)
		assert.Equal(t, http.StatusUnauthorized, status, "needs a signed-in user")

		alice := login(t, "alice@ext.test")
		status, body := do(t, http.MethodPost, "/auth/extension-token", alice, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "alice@ext.test", body["email"])
		assert.Equal(t, float64(30*24*3600), body["expiresIn"])

		// the token works like the session it came from
		tok := body["accessToken"].(string)
		status, me := do(t, http.MethodGet, "/me", tok, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "alice@ext.test", me["email"])

		// but it can't mint another one: renewing needs a sign-in to the web app
		status, _ = do(t, http.MethodPost, "/auth/extension-token", tok, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
	})
}
