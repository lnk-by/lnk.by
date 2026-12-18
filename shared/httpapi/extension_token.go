package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/auth"
)

// extensionTTL is how long the browser extension's token lasts; it then asks the user to reconnect.
const extensionTTL = 30 * 24 * time.Hour

// extensionToken mints an ordinary session token for the caller (it can do what the user can) with the
// extension's longer lifetime, signed like the mode's own sessions.
func extensionToken(c *gin.Context, mode string) {
	p := principalOf(c)
	secret := auth.SessionSecret()
	if mode == "dev" {
		secret = auth.DevSecret()
	}
	tok, err := auth.GenerateSessionToken(secret, p.ID, p.Email, nil, extensionTTL)
	respond(c, http.StatusOK, gin.H{"accessToken": tok, "email": p.Email, "expiresIn": int(extensionTTL.Seconds())}, err)
}
