package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/auth"
)

// extensionTTL is how long the browser extension's token lasts; it then asks the user to reconnect.
const extensionTTL = 30 * 24 * time.Hour

// extensionToken mints a session token for the caller (it can do what the user can) with the extension's
// longer lifetime, signed like the mode's own sessions. Only an ordinary (web app) session can ask: an
// extension token can't renew itself, so a leaked one dies within 30 days and reconnecting needs a sign-in.
func extensionToken(c *gin.Context, mode string) {
	if auth.IsExtensionRequest(c.Request) {
		abort(c, http.StatusForbidden, "sign in to the web app to connect the extension")
		return
	}
	p := principalOf(c)
	secret := auth.SessionSecret()
	if mode == "dev" {
		secret = auth.DevSecret()
	}
	tok, err := auth.GenerateExtensionToken(secret, p.ID, p.Email, extensionTTL)
	respond(c, http.StatusOK, gin.H{"accessToken": tok, "email": p.Email, "expiresIn": int(extensionTTL.Seconds())}, err)
}
