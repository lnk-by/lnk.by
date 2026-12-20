package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/mailer"
	"github.com/lnk.by/shared/ratelimit"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/invitation"
	"github.com/lnk.by/shared/service/localauth"
	"github.com/lnk.by/shared/service/logincode"
	"github.com/lnk.by/shared/service/platformrole"
	"github.com/lnk.by/shared/utils"
)

const (
	sessionTTL = 24 * time.Hour
	verifyTTL  = 24 * time.Hour
	resetTTL   = time.Hour
)

// Abuse limiters (per-process). credsLimiter guards credential guessing (login/reset) by ip+email;
// mailLimiter guards email floods (signup/reset-request/resend) by ip.
var (
	credsLimiter = ratelimit.New(10, 15*time.Minute)
	mailLimiter  = ratelimit.New(15, time.Hour)
)

// throttle enforces a limiter for key; on exceed it writes 429 + Retry-After and returns false.
func throttle(c *gin.Context, lim *ratelimit.Limiter, key string) bool {
	ok, retry := lim.Allow(key)
	if !ok {
		c.Header("Retry-After", fmt.Sprintf("%.0f", retry.Seconds()))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many attempts — try again later"})
		return false
	}
	return true
}

// appMailer resolves the configured transactional mailer lazily (on first send) — NOT at package
// init, which would run before the server loads .env and so always pick the default log transport.
var appMailer = sync.OnceValue(mailer.FromEnv)

// requireVerification reports whether email must be verified before login. REQUIRE_EMAIL_VERIFICATION
// overrides; otherwise it's on iff a real mail transport is configured (so a self-host without email
// isn't locked out — signup auto-verifies there).
func requireVerification() bool {
	switch strings.ToLower(os.Getenv("REQUIRE_EMAIL_VERIFICATION")) {
	case "true", "1", "on", "yes":
		return true
	case "false", "0", "off", "no":
		return false
	}
	return mailer.HasRealTransport()
}

// enabledOAuthProviders lists configured social-login providers (filled in by the OAuth layer, PR-F).
func enabledOAuthProviders() []string { return oauthProviderNames() }

// registerLocalAuthRoutes mounts /auth/* — only when AUTH_MODE=local.
func registerLocalAuthRoutes(r *gin.Engine) {
	g := r.Group("/auth")
	g.POST("/signup", authSignup)
	g.POST("/login", authLogin)
	g.POST("/logout", func(c *gin.Context) { // stateless; the client drops the token
		c.Status(http.StatusNoContent)
		if p := principalOf(c); !p.IsAnonymous() {
			authSuccess(c, "auth.logout", p.ID, p.Email, nil)
		}
	})
	g.POST("/verify-email", authVerifyEmail)
	g.POST("/resend-verification", authResendVerification)
	g.POST("/request-reset", authRequestReset)
	g.POST("/reset", authReset)
	g.POST("/request-code", authRequestCode) // passwordless: email a one-time sign-in code
	g.POST("/verify-code", authVerifyCode)
	// Linked social accounts (authenticated): list, mint a link-token, unlink.
	g.GET("/identities", func(c *gin.Context) {
		if requireUser(c) {
			list, err := localauth.ListIdentities(c.Request.Context(), principalOf(c).ID)
			respond(c, http.StatusOK, list, err)
		}
	})
	g.POST("/link-token", func(c *gin.Context) {
		if requireUser(c) {
			tok, err := auth.GeneratePurposeToken(auth.SessionSecret(), "", principalOf(c).ID, auth.PurposeLink, 10*time.Minute)
			respond(c, http.StatusOK, gin.H{"linkToken": tok}, err)
		}
	})
	g.DELETE("/identities/:provider", func(c *gin.Context) {
		if requireUser(c) {
			respond(c, http.StatusOK, gin.H{"ok": true}, localauth.Unlink(c.Request.Context(), principalOf(c).ID, c.Param("provider")))
		}
	})
	registerOAuthRoutes(r) // social login (/auth/oauth/:provider/start|callback)
}

// issueSession mints a session token for the account and returns it.
func issueSession(c *gin.Context, acc *localauth.Account) {
	tok, err := auth.GenerateSessionToken(auth.SessionSecret(), acc.ID, acc.Email, nil, sessionTTL)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"accessToken": tok, "sub": acc.ID.String(), "email": acc.Email})
}

func authSignup(c *gin.Context) {
	var body struct{ Email, Name, Password string }
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email, name and password are required", service.ErrValidation))
		return
	}
	if !throttle(c, mailLimiter, c.ClientIP()) {
		return
	}
	ctx := c.Request.Context()
	verified := !requireVerification()
	acc, err := localauth.SignUp(ctx, body.Email, body.Name, body.Password, verified)
	switch {
	case errors.Is(err, localauth.ErrEmailTaken):
		respond(c, http.StatusConflict, nil, fmt.Errorf("%w: %v", service.ErrConflict, err))
		authFailure(c, "auth.signup.failed", body.Email, "email_taken", http.StatusConflict, nil)
		return
	case errors.Is(err, auth.ErrWeakPassword):
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: password %v", service.ErrValidation, strings.TrimPrefix(err.Error(), "weak password: ")))
		return
	case err != nil:
		respond(c, http.StatusOK, nil, err)
		return
	}
	authSuccess(c, "auth.signup", acc.ID, acc.Email, map[string]any{"method": "password", "emailVerified": verified})
	if verified {
		issueSession(c, acc)
		return
	}
	sendVerification(c, acc)
	c.JSON(http.StatusAccepted, gin.H{"message": "Check your email to verify your account."})
}

func authLogin(c *gin.Context) {
	var body struct{ Email, Password string }
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email and password are required", service.ErrValidation))
		return
	}
	if !throttle(c, credsLimiter, c.ClientIP()+"|"+strings.ToLower(strings.TrimSpace(body.Email))) {
		authFailure(c, "auth.login.throttled", body.Email, "too_many_attempts", http.StatusTooManyRequests, map[string]any{"method": "password"})
		return
	}
	acc, err := localauth.Login(c.Request.Context(), body.Email, body.Password)
	if err != nil {
		respond(c, http.StatusUnauthorized, nil, fmt.Errorf("%w: %v", service.ErrForbidden, localauth.ErrInvalidLogin))
		authFailure(c, "auth.login.failed", body.Email, "invalid_credentials", http.StatusUnauthorized, map[string]any{"method": "password"})
		return
	}
	if acc.Status != utils.StatusActive {
		// "account ..." prefix lets the web app surface the blocked screen.
		c.JSON(http.StatusForbidden, gin.H{"error": "account is " + string(acc.Status)})
		authFailure(c, "auth.login.failed", acc.Email, "account_"+string(acc.Status), http.StatusForbidden, map[string]any{"method": "password"})
		return
	}
	if requireVerification() && !acc.EmailVerified {
		c.JSON(http.StatusForbidden, gin.H{"error": "email not verified", "needsVerification": true})
		authFailure(c, "auth.login.failed", acc.Email, "email_not_verified", http.StatusForbidden, map[string]any{"method": "password"})
		return
	}
	issueSession(c, acc)
	authSuccess(c, "auth.login", acc.ID, acc.Email, map[string]any{"method": "password"})
}

func authVerifyEmail(c *gin.Context) {
	var body struct{ Token string }
	if err := c.ShouldBindJSON(&body); err != nil || body.Token == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: token is required", service.ErrValidation))
		return
	}
	ctx := c.Request.Context()
	id, err := auth.ParsePurposeToken(body.Token, auth.SessionSecret(), "", auth.PurposeVerify)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid or expired verification link", service.ErrValidation))
		authFailure(c, "auth.email_verification.failed", "", "invalid_link", http.StatusBadRequest, nil)
		return
	}
	if err := localauth.MarkVerified(ctx, id); err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	acc, err := localauth.ByID(ctx, id)
	if err != nil || acc == nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: account not found", service.ErrValidation))
		return
	}
	issueSession(c, acc) // verifying also logs them in
	authSuccess(c, "auth.email_verified", acc.ID, acc.Email, nil)
}

func authResendVerification(c *gin.Context) {
	var body struct{ Email string }
	_ = c.ShouldBindJSON(&body)
	if !throttle(c, mailLimiter, c.ClientIP()) {
		return
	}
	if acc, err := localauth.ByEmail(c.Request.Context(), body.Email); err == nil && acc != nil && !acc.EmailVerified {
		sendVerification(c, acc)
	}
	c.JSON(http.StatusAccepted, gin.H{"message": "If that account needs verification, we've sent a new link."})
}

func authRequestReset(c *gin.Context) {
	var body struct{ Email string }
	_ = c.ShouldBindJSON(&body)
	if !throttle(c, mailLimiter, c.ClientIP()) {
		return
	}
	if acc, err := localauth.ByEmail(c.Request.Context(), body.Email); err == nil && acc != nil {
		tok, e := auth.GeneratePurposeToken(auth.SessionSecret(), acc.PasswordAnchor, acc.ID, auth.PurposeReset, resetTTL)
		if e == nil {
			link := appBaseURL(c) + "/reset?token=" + tok
			_ = appMailer().Send(c.Request.Context(), acc.Email, "Reset your lnk.by password",
				"Reset your password:\n\n"+link+"\n\nThis link expires in 1 hour. If you didn't ask, ignore this.",
				`<p>Reset your password:</p><p><a href="`+link+`">`+link+`</a></p><p>This link expires in 1 hour.</p>`)
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"message": "If that email has an account, we've sent a reset link."})
	authRequested(c, "auth.password_reset.requested", body.Email)
}

func authReset(c *gin.Context) {
	var body struct{ Token, Password string }
	if err := c.ShouldBindJSON(&body); err != nil || body.Token == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: token and password are required", service.ErrValidation))
		return
	}
	if !throttle(c, credsLimiter, "reset|"+c.ClientIP()) {
		authFailure(c, "auth.password_reset.throttled", "", "too_many_attempts", http.StatusTooManyRequests, nil)
		return
	}
	ctx := c.Request.Context()
	// Find the account via the token's (unverified) subject, then verify the signature against its
	// CURRENT password anchor — a token issued before the last password change won't verify.
	id, err := auth.PeekSubject(body.Token)
	if err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid reset link", service.ErrValidation))
		return
	}
	acc, err := localauth.ByID(ctx, id)
	if err != nil || acc == nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: invalid reset link", service.ErrValidation))
		return
	}
	if _, err := auth.ParsePurposeToken(body.Token, auth.SessionSecret(), acc.PasswordAnchor, auth.PurposeReset); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: this reset link is invalid or already used", service.ErrValidation))
		authFailure(c, "auth.password_reset.failed", acc.Email, "invalid_link", http.StatusBadRequest, nil)
		return
	}
	if err := localauth.SetPassword(ctx, id, body.Password); err != nil {
		if errors.Is(err, auth.ErrWeakPassword) {
			respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: password %v", service.ErrValidation, strings.TrimPrefix(err.Error(), "weak password: ")))
			return
		}
		respond(c, http.StatusOK, nil, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Password updated. You can sign in now."})
	authSuccess(c, "auth.password_reset.completed", acc.ID, acc.Email, nil)
}

// sendOrgInvite emails an org invitation link to its recipient (server-side delivery). The caller
// must be an admin of the invite's org (enforced at the route).
func sendOrgInvite(c *gin.Context, token string) {
	d, err := invitation.Describe(c.Request.Context(), token)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if d.Email == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: this invitation has no email to send to", service.ErrValidation))
		return
	}
	link := appBaseURL(c) + "/invite/" + token
	sendInviteMail(c, d.Email, "Join "+d.OrganizationName+" on lnk.by",
		"You've been invited to the \""+d.OrganizationName+"\" workspace on lnk.by.", link)
}

// sendSuperadminInvite emails a platform-admin invitation link (superadmin only).
func sendSuperadminInvite(c *gin.Context, token string) {
	email, _, err := platformrole.DescribeInvite(c.Request.Context(), token)
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if email == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: this invitation has no email to send to", service.ErrValidation))
		return
	}
	link := appBaseURL(c) + "/superadmin-invite/" + token
	sendInviteMail(c, email, "You're invited to administer lnk.by",
		"You've been invited to become a platform administrator on lnk.by.", link)
}

// sendInviteMail delivers an invitation email via the configured transport (requires a real one).
func sendInviteMail(c *gin.Context, to, subject, intro, link string) {
	if !mailer.HasRealTransport() {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is not configured on this server", service.ErrValidation))
		return
	}
	text := intro + "\n\nAccept your invitation:\n" + link + "\n\nIf you weren't expecting this, you can ignore it."
	html := "<p>" + intro + "</p><p><a href=\"" + link + "\">Accept your invitation</a></p><p>" + link + "</p>"
	err := appMailer().Send(c.Request.Context(), to, subject, text, html)
	respond(c, http.StatusOK, gin.H{"sent": err == nil, "to": to}, err)
}

// emailChannel delivers a one-time login code by email (the first logincode.Channel; SMS/WhatsApp
// would be sibling channels later).
type emailChannel struct{}

func (emailChannel) Name() string { return logincode.ChannelEmail }
func (emailChannel) Send(ctx context.Context, to, code string) error {
	return appMailer().Send(ctx, to, "Your lnk.by sign-in code",
		"Your sign-in code is "+code+"\n\nIt expires in 10 minutes. If you didn't request it, ignore this email.",
		"<p>Your sign-in code is</p><p style=\"font-size:26px;font-weight:700;letter-spacing:3px\">"+code+"</p><p>It expires in 10 minutes.</p>")
}

// authRequestCode emails a one-time sign-in code (passwordless). Requires a real mail transport.
func authRequestCode(c *gin.Context) {
	var body struct{ Email string }
	if err := c.ShouldBindJSON(&body); err != nil || strings.TrimSpace(body.Email) == "" {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email is required", service.ErrValidation))
		return
	}
	if !mailer.HasRealTransport() {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: code sign-in is not available on this server", service.ErrValidation))
		return
	}
	if !throttle(c, mailLimiter, c.ClientIP()) {
		return
	}
	_ = logincode.Request(c.Request.Context(), emailChannel{}, body.Email)
	// Always 202 — don't reveal whether the email has an account (it's created on first verify anyway).
	c.JSON(http.StatusAccepted, gin.H{"message": "If that email is valid, we've sent a code."})
	authRequested(c, "auth.login_code.requested", body.Email)
}

// authVerifyCode checks a sign-in code and logs the user in (creating the account on first use).
func authVerifyCode(c *gin.Context) {
	var body struct{ Email, Code string }
	if err := c.ShouldBindJSON(&body); err != nil {
		respond(c, http.StatusBadRequest, nil, fmt.Errorf("%w: email and code are required", service.ErrValidation))
		return
	}
	if !throttle(c, credsLimiter, c.ClientIP()+"|code|"+strings.ToLower(strings.TrimSpace(body.Email))) {
		authFailure(c, "auth.login.throttled", body.Email, "too_many_attempts", http.StatusTooManyRequests, map[string]any{"method": "code"})
		return
	}
	ctx := c.Request.Context()
	ok, err := logincode.Verify(ctx, logincode.ChannelEmail, body.Email, strings.TrimSpace(body.Code))
	if err != nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if !ok {
		respond(c, http.StatusUnauthorized, nil, fmt.Errorf("%w: invalid or expired code", service.ErrForbidden))
		authFailure(c, "auth.login.failed", body.Email, "invalid_code", http.StatusUnauthorized, map[string]any{"method": "code"})
		return
	}
	acc, err := localauth.ResolveEmailLogin(ctx, body.Email)
	if err != nil || acc == nil {
		respond(c, http.StatusOK, nil, err)
		return
	}
	if acc.Status != utils.StatusActive {
		c.JSON(http.StatusForbidden, gin.H{"error": "account is " + string(acc.Status)})
		authFailure(c, "auth.login.failed", acc.Email, "account_"+string(acc.Status), http.StatusForbidden, map[string]any{"method": "code"})
		return
	}
	issueSession(c, acc)
	authSuccess(c, "auth.login", acc.ID, acc.Email, map[string]any{"method": "code"})
}

// sendVerification emails a verification link (best-effort).
func sendVerification(c *gin.Context, acc *localauth.Account) {
	tok, err := auth.GeneratePurposeToken(auth.SessionSecret(), "", acc.ID, auth.PurposeVerify, verifyTTL)
	if err != nil {
		return
	}
	link := appBaseURL(c) + "/verify?token=" + tok
	_ = appMailer().Send(c.Request.Context(), acc.Email, "Verify your lnk.by email",
		"Welcome! Verify your email:\n\n"+link+"\n\nThis link expires in 24 hours.",
		`<p>Welcome! Verify your email:</p><p><a href="`+link+`">`+link+`</a></p><p>This link expires in 24 hours.</p>`)
}

// appBaseURL is the frontend origin for email links: APP_BASE_URL, else the request's own origin.
func appBaseURL(c *gin.Context) string {
	if b := strings.TrimRight(os.Getenv("APP_BASE_URL"), "/"); b != "" {
		return b
	}
	scheme := "https"
	if c.Request.TLS == nil && c.GetHeader("X-Forwarded-Proto") == "" {
		scheme = "http"
	}
	return scheme + "://" + c.Request.Host
}
