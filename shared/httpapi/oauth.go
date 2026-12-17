package httpapi

import (
	"os"
	"sort"
	"strings"
)

// oauthProvider is a configured social-login provider. Built entirely on stdlib HTTP: we do the
// authorization-code exchange ourselves and read the identity from the provider's userinfo endpoint
// (no id_token verification needed — the access token comes straight from the token endpoint over TLS,
// authenticated by our client secret + PKCE, so userinfo is trustworthy). See docs/AUTH.md.
type oauthProvider struct {
	name         string
	authURL      string
	tokenURL     string
	userinfoURL  string
	scopes       string
	clientID     string
	clientSecret string
	// field names in the userinfo JSON (providers differ)
	subField, emailField, nameField, verifiedField string
	// emailsURL is a secondary endpoint for providers (GitHub) whose userinfo may omit the email.
	emailsURL string
}

// providerDefs are the known providers; one is active only when its client id/secret env vars are set
// (OAUTH_<NAME>_CLIENT_ID / _CLIENT_SECRET). Custom OIDC can be added the same way.
func providerDefs() map[string]oauthProvider {
	return map[string]oauthProvider{
		"google": {
			name:        "google",
			authURL:     "https://accounts.google.com/o/oauth2/v2/auth",
			tokenURL:    "https://oauth2.googleapis.com/token",
			userinfoURL: "https://openidconnect.googleapis.com/v1/userinfo",
			scopes:      "openid email profile",
			subField:    "sub", emailField: "email", nameField: "name", verifiedField: "email_verified",
		},
		"github": {
			name:        "github",
			authURL:     "https://github.com/login/oauth/authorize",
			tokenURL:    "https://github.com/login/oauth/access_token",
			userinfoURL: "https://api.github.com/user",
			emailsURL:   "https://api.github.com/user/emails",
			scopes:      "read:user user:email",
			subField:    "id", emailField: "email", nameField: "name",
		},
		"facebook": {
			name:        "facebook",
			authURL:     "https://www.facebook.com/v19.0/dialog/oauth",
			tokenURL:    "https://graph.facebook.com/v19.0/oauth/access_token",
			userinfoURL: "https://graph.facebook.com/me?fields=id,name,email",
			scopes:      "email",
			subField:    "id", emailField: "email", nameField: "name",
		},
	}
}

// lookupProvider returns the named provider with its configured credentials, and whether it's enabled.
func lookupProvider(name string) (oauthProvider, bool) {
	p, ok := providerDefs()[name]
	if !ok {
		return oauthProvider{}, false
	}
	env := "OAUTH_" + strings.ToUpper(name)
	p.clientID = os.Getenv(env + "_CLIENT_ID")
	p.clientSecret = os.Getenv(env + "_CLIENT_SECRET")
	if p.clientID == "" || p.clientSecret == "" {
		return oauthProvider{}, false
	}
	return p, true
}

// oauthProviderNames lists enabled providers (for /config → the frontend's social buttons).
func oauthProviderNames() []string {
	var out []string
	for name := range providerDefs() {
		if _, ok := lookupProvider(name); ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
