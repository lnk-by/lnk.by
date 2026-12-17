package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/service/localauth"
	"github.com/lnk.by/shared/utils"
)

var oauthHTTP = &http.Client{Timeout: 10 * time.Second}

// registerOAuthRoutes mounts the social-login start/callback (under AUTH_MODE=local, alongside /auth).
func registerOAuthRoutes(r *gin.Engine) {
	r.GET("/auth/oauth/:provider/start", oauthStart)
	r.GET("/auth/oauth/:provider/callback", oauthCallback)
}

// oauthStart redirects to the provider's consent screen with PKCE + a signed state. A `link` query
// param (an authenticated link-token from /auth/link-token) switches the callback into "attach this
// provider to my account" mode.
func oauthStart(c *gin.Context) {
	p, ok := lookupProvider(c.Param("provider"))
	if !ok {
		c.String(http.StatusNotFound, "unknown or unconfigured provider")
		return
	}
	verifier := randString(48)
	state, err := signOAuthState(safeNext(c.Query("next")), verifier, c.Query("link"))
	if err != nil {
		c.String(http.StatusInternalServerError, "oauth init failed")
		return
	}
	q := url.Values{}
	q.Set("client_id", p.clientID)
	q.Set("redirect_uri", oauthRedirectURI(c, p.name))
	q.Set("response_type", "code")
	q.Set("scope", p.scopes)
	q.Set("state", state)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	c.Redirect(http.StatusFound, p.authURL+"?"+q.Encode())
}

// oauthCallback completes the exchange, resolves the account, and hands a session token to the SPA.
func oauthCallback(c *gin.Context) {
	p, ok := lookupProvider(c.Param("provider"))
	if !ok {
		c.String(http.StatusNotFound, "unknown or unconfigured provider")
		return
	}
	if c.Query("error") != "" {
		oauthFail(c, "denied")
		return
	}
	next, verifier, link, err := parseOAuthState(c.Query("state"))
	if err != nil || c.Query("code") == "" {
		oauthFail(c, "state")
		return
	}
	ctx := c.Request.Context()
	token, err := exchangeCode(ctx, p, c.Query("code"), verifier, oauthRedirectURI(c, p.name))
	if err != nil {
		oauthFail(c, "exchange")
		return
	}
	ext, err := fetchIdentity(ctx, p, token)
	if err != nil {
		oauthFail(c, "userinfo")
		return
	}

	// Link mode: an authenticated user attaching this provider to their existing account.
	if link != "" {
		uid, perr := auth.ParsePurposeToken(link, auth.SessionSecret(), "", auth.PurposeLink)
		if perr != nil {
			oauthFail(c, "link_expired")
			return
		}
		if lerr := localauth.LinkToAccount(ctx, uid, ext); lerr != nil {
			c.Redirect(http.StatusFound, appBaseURL(c)+"/settings?linkError="+p.name)
			return
		}
		c.Redirect(http.StatusFound, appBaseURL(c)+"/settings?linked="+p.name)
		return
	}

	acc, err := localauth.ResolveOAuth(ctx, ext)
	switch {
	case errors.Is(err, localauth.ErrLinkRequired):
		oauthFail(c, "link_required")
		return
	case err != nil || acc == nil:
		oauthFail(c, "failed")
		return
	case acc.Status != utils.StatusActive:
		oauthFail(c, "account_"+string(acc.Status))
		return
	}
	sess, err := auth.GenerateSessionToken(auth.SessionSecret(), acc.ID, acc.Email, nil, sessionTTL)
	if err != nil {
		oauthFail(c, "session")
		return
	}
	// Hand the token to the SPA's callback route, which stores it and navigates to `next`.
	c.Redirect(http.StatusFound, appBaseURL(c)+"/auth/callback?token="+url.QueryEscape(sess)+"&next="+url.QueryEscape(next))
}

func oauthFail(c *gin.Context, reason string) {
	c.Redirect(http.StatusFound, appBaseURL(c)+"/login?authError="+url.QueryEscape(reason))
}

func oauthRedirectURI(c *gin.Context, provider string) string {
	return appBaseURL(c) + "/auth/oauth/" + provider + "/callback"
}

// exchangeCode swaps the authorization code for an access token.
func exchangeCode(ctx context.Context, p oauthProvider, code, verifier, redirectURI string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", p.clientID)
	form.Set("client_secret", p.clientSecret)
	form.Set("code_verifier", verifier)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json") // GitHub returns form-encoded otherwise
	resp, err := oauthHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange: %s", resp.Status)
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("token exchange: no access_token")
	}
	return out.AccessToken, nil
}

// fetchIdentity reads the user's identity from the provider's userinfo endpoint.
func fetchIdentity(ctx context.Context, p oauthProvider, accessToken string) (localauth.ExternalIdentity, error) {
	info, err := getJSON(ctx, p.userinfoURL, accessToken)
	if err != nil {
		return localauth.ExternalIdentity{}, err
	}
	ext := localauth.ExternalIdentity{
		Provider: p.name,
		Subject:  jsonStr(info[p.subField]),
		Email:    jsonStr(info[p.emailField]),
		Name:     jsonStr(info[p.nameField]),
	}
	if p.verifiedField != "" {
		ext.EmailVerified = jsonBool(info[p.verifiedField])
	}
	// GitHub omits a private email from /user; fetch the primary verified one from /user/emails.
	if ext.Email == "" && p.emailsURL != "" {
		if email, verified := githubPrimaryEmail(ctx, p.emailsURL, accessToken); email != "" {
			ext.Email, ext.EmailVerified = email, verified
		}
	}
	if ext.Subject == "" || ext.Email == "" {
		return ext, fmt.Errorf("userinfo missing subject/email")
	}
	return ext, nil
}

func githubPrimaryEmail(ctx context.Context, emailsURL, token string) (string, bool) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, emailsURL, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := oauthHTTP.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&emails)
	for _, e := range emails {
		if e.Primary {
			return e.Email, e.Verified
		}
	}
	return "", false
}

func getJSON(ctx context.Context, endpoint, token string) (map[string]any, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("userinfo: %s", resp.Status)
	}
	var m map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// --- state (signed CSRF + PKCE verifier) ---

func signOAuthState(next, verifier, link string) (string, error) {
	claims := jwt.MapClaims{"next": next, "cv": verifier, "link": link, "purpose": "oauth", "exp": time.Now().Add(10 * time.Minute).Unix()}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(auth.SessionSecret()))
}

func parseOAuthState(raw string) (next, verifier, link string, err error) {
	token, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return []byte(auth.SessionSecret()), nil }, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return "", "", "", err
	}
	claims, ok := token.Claims.(jwt.MapClaims)
	if !ok || !token.Valid {
		return "", "", "", fmt.Errorf("bad state")
	}
	if p, _ := claims["purpose"].(string); p != "oauth" {
		return "", "", "", fmt.Errorf("bad state purpose")
	}
	next, _ = claims["next"].(string)
	verifier, _ = claims["cv"].(string)
	link, _ = claims["link"].(string)
	return safeNext(next), verifier, link, nil
}

// --- small helpers ---

// safeNext guards against open redirects: only in-app absolute paths are allowed.
func safeNext(next string) string {
	if strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") {
		return next
	}
	return "/"
}

func randString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func jsonStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprintf("%.0f", t)
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func jsonBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t == "true"
	default:
		return false
	}
}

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
