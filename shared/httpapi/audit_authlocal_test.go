package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/auth"
	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/httpapi"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/localauth"
	"github.com/lnk.by/shared/service/logincode"
	testdb "github.com/lnk.by/shared/test/db"
)

const auditLocalSecret = "audit-test-session-secret-0123456789"

var auditLocalTables = append(append([]string{}, auditTables...), "auth_identity", "login_code")

// auditLocalServer starts a router in AUTH_MODE=local. BuildRouter swaps the package's authenticator, so
// the shared (dev-auth) server can't be used until cleanup puts the dev one back: read the log with
// auditEvents meanwhile.
func auditLocalServer(t *testing.T) string {
	t.Helper()
	t.Setenv("AUTH_MODE", "local")
	t.Setenv("SESSION_SECRET", auditLocalSecret)
	t.Setenv("REQUIRE_EMAIL_VERIFICATION", "false")
	authn, err := auth.FromEnv(context.Background())
	require.NoError(t, err)
	local := httptest.NewServer(httpapi.BuildRouter(authn))
	t.Cleanup(func() {
		local.Close()
		httpapi.BuildRouter(auth.NewDevAuthenticator(auth.DevSecret()))
	})
	return local.URL
}

// auditLocalPost posts JSON and returns the status and the decoded body.
func auditLocalPost(t *testing.T, url, token string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// auditEvents reads the log directly (newest first), keeping only entries with exactly this action.
func auditEvents(t *testing.T, action string) []audit.Entry {
	t.Helper()
	res, err := audit.Query(context.Background(), audit.Filter{Action: action}, audit.Sort{}, audit.Page{Limit: 500})
	require.NoError(t, err)
	var out []audit.Entry
	for _, e := range res.Entries {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

// auditOneEvent asserts exactly one entry with this action and returns it.
func auditOneEvent(t *testing.T, action string) audit.Entry {
	t.Helper()
	es := auditEvents(t, action)
	require.Len(t, es, 1, action)
	return es[0]
}

func auditChange(e audit.Entry, field string) any { return e.Changes[field].After }

func auditExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	_, err = conn.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}

const auditLocalPW = "correct horse battery staple 42"

func auditSignUp(t *testing.T, email string, verified bool) *localauth.Account {
	t.Helper()
	acc, err := localauth.SignUp(context.Background(), email, "Test", auditLocalPW, verified)
	require.NoError(t, err)
	return acc
}

func auditBlock(t *testing.T, email string) {
	t.Helper()
	auditExec(t, "UPDATE customer SET status = 'blocked' WHERE email = $1", email)
}

// auditAssertFailure checks a failure entry: anonymous actor, the reason, and the account (by label) when
// the email belongs to one, else only the email's hash.
func auditAssertFailure(t *testing.T, e audit.Entry, reason, label string, status int) {
	t.Helper()
	assert.Equal(t, audit.ResultFailure, e.Result)
	assert.Equal(t, audit.ActorAnonymous, e.ActorKind)
	assert.Equal(t, reason, auditChange(e, "reason"))
	assert.Equal(t, status, e.HTTPStatus)
	if label != "" {
		assert.Equal(t, label, e.ObjectLabel)
		assert.NotEmpty(t, e.ObjectID)
		assert.Nil(t, auditChange(e, "emailSha256"))
	} else {
		assert.Empty(t, e.ObjectLabel)
	}
}

// Password sign-in failures and the email/reset flows, each with its audit entry.
func TestAuditLocalAuthFailures(t *testing.T) {
	testdb.WithTables(t, auditLocalTables, func() {
		base := auditLocalServer(t)

		// signup with a taken email
		auditSignUp(t, "taken@audit.test", true)
		status, _ := auditLocalPost(t, base+"/auth/signup", "", map[string]string{"email": "taken@audit.test", "name": "T", "password": auditLocalPW})
		require.Equal(t, http.StatusConflict, status)
		auditAssertFailure(t, auditOneEvent(t, "auth.signup.failed"), "email_taken", "taken@audit.test", http.StatusConflict)

		// a blocked account with the right password
		auditSignUp(t, "blocked@audit.test", true)
		auditBlock(t, "blocked@audit.test")
		status, _ = auditLocalPost(t, base+"/auth/login", "", map[string]string{"email": "blocked@audit.test", "password": auditLocalPW})
		require.Equal(t, http.StatusForbidden, status)
		e := auditOneEvent(t, "auth.login.failed")
		auditAssertFailure(t, e, "account_blocked", "blocked@audit.test", http.StatusForbidden)
		assert.Equal(t, "password", auditChange(e, "method"))

		// an unverified email when verification is required; then verifying (a bad link, a good one)
		t.Setenv("REQUIRE_EMAIL_VERIFICATION", "true")
		unv := auditSignUp(t, "unverified@audit.test", false)
		status, body := auditLocalPost(t, base+"/auth/login", "", map[string]string{"email": "unverified@audit.test", "password": auditLocalPW})
		require.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, true, body["needsVerification"])
		var notVerified []audit.Entry
		for _, e := range auditEvents(t, "auth.login.failed") {
			if e.ObjectLabel == "unverified@audit.test" {
				notVerified = append(notVerified, e)
			}
		}
		require.Len(t, notVerified, 1)
		auditAssertFailure(t, notVerified[0], "email_not_verified", "unverified@audit.test", http.StatusForbidden)

		status, _ = auditLocalPost(t, base+"/auth/verify-email", "", map[string]string{"token": "not-a-token"})
		require.Equal(t, http.StatusBadRequest, status)
		auditAssertFailure(t, auditOneEvent(t, "auth.email_verification.failed"), "invalid_link", "", http.StatusBadRequest)
		tok, err := auth.GeneratePurposeToken(auditLocalSecret, "", unv.ID, auth.PurposeVerify, time.Hour)
		require.NoError(t, err)
		status, body = auditLocalPost(t, base+"/auth/verify-email", "", map[string]string{"token": tok})
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, body["accessToken"])
		e = auditOneEvent(t, "auth.email_verified")
		assert.Equal(t, audit.ResultSuccess, e.Result)
		assert.Equal(t, "unverified@audit.test", e.ActorEmail)
		assert.Equal(t, unv.ID.String(), e.ObjectID)
		t.Setenv("REQUIRE_EMAIL_VERIFICATION", "false")

		// password guessing: the 11th attempt within the window is throttled, and recorded as such
		auditSignUp(t, "guess@audit.test", true)
		for i := 0; i < 10; i++ {
			status, _ = auditLocalPost(t, base+"/auth/login", "", map[string]string{"email": "guess@audit.test", "password": "wrong password!!"})
			require.Equal(t, http.StatusForbidden, status)
		}
		status, _ = auditLocalPost(t, base+"/auth/login", "", map[string]string{"email": "guess@audit.test", "password": auditLocalPW})
		require.Equal(t, http.StatusTooManyRequests, status, "throttled even with the right password")
		e = auditOneEvent(t, "auth.login.throttled")
		auditAssertFailure(t, e, "too_many_attempts", "guess@audit.test", http.StatusTooManyRequests)
		assert.Equal(t, "password", auditChange(e, "method"))
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%wrong password%' OR audit_log::text LIKE '%battery staple%'"))

		// reset requests: a known account is named, an unknown email only hashed
		status, _ = auditLocalPost(t, base+"/auth/request-reset", "", map[string]string{"email": "taken@audit.test"})
		require.Equal(t, http.StatusAccepted, status)
		status, _ = auditLocalPost(t, base+"/auth/request-reset", "", map[string]string{"email": "stranger@audit.test"})
		require.Equal(t, http.StatusAccepted, status)
		reqs := auditEvents(t, "auth.password_reset.requested")
		require.Len(t, reqs, 2)
		byLabel := map[string]audit.Entry{}
		for _, e := range reqs {
			byLabel[e.ObjectLabel] = e
			assert.Equal(t, audit.ActorAnonymous, e.ActorKind)
			assert.Equal(t, http.StatusAccepted, e.HTTPStatus)
		}
		assert.Contains(t, byLabel, "taken@audit.test")
		require.Contains(t, byLabel, "")
		assert.Len(t, auditChange(byLabel[""], "emailSha256"), 16)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE audit_log::text LIKE '%stranger@audit.test%'"))

		// resetting: a link signed for an older password fails, a current one completes
		acc, err := localauth.ByEmail(context.Background(), "taken@audit.test")
		require.NoError(t, err)
		stale, err := auth.GeneratePurposeToken(auditLocalSecret, "an older password", acc.ID, auth.PurposeReset, time.Hour)
		require.NoError(t, err)
		status, _ = auditLocalPost(t, base+"/auth/reset", "", map[string]string{"token": stale, "password": "a brand new password 77"})
		require.Equal(t, http.StatusBadRequest, status)
		auditAssertFailure(t, auditOneEvent(t, "auth.password_reset.failed"), "invalid_link", "taken@audit.test", http.StatusBadRequest)
		good, err := auth.GeneratePurposeToken(auditLocalSecret, acc.PasswordAnchor, acc.ID, auth.PurposeReset, time.Hour)
		require.NoError(t, err)
		status, _ = auditLocalPost(t, base+"/auth/reset", "", map[string]string{"token": good, "password": "a brand new password 77"})
		require.Equal(t, http.StatusOK, status)
		e = auditOneEvent(t, "auth.password_reset.completed")
		assert.Equal(t, "taken@audit.test", e.ActorEmail)
		assert.Equal(t, audit.ResultSuccess, e.Result)

		// reset attempts are throttled per client (this test owns the limiter's "reset|<ip>" key)
		throttled := false
		for i := 0; i < 12 && !throttled; i++ {
			status, _ = auditLocalPost(t, base+"/auth/reset", "", map[string]string{"token": "x.y.z", "password": "whatever password 1"})
			throttled = status == http.StatusTooManyRequests
		}
		require.True(t, throttled)
		auditAssertFailure(t, auditOneEvent(t, "auth.password_reset.throttled"), "too_many_attempts", "", http.StatusTooManyRequests)
	})
}

// auditCodeChannel captures the code instead of sending it.
type auditCodeChannel struct{ code string }

func (c *auditCodeChannel) Name() string { return logincode.ChannelEmail }
func (c *auditCodeChannel) Send(_ context.Context, _, code string) error {
	c.code = code
	return nil
}

func auditIssueCode(t *testing.T, email string) string {
	t.Helper()
	ch := &auditCodeChannel{}
	require.NoError(t, logincode.Request(context.Background(), ch, email))
	require.NotEmpty(t, ch.code)
	return ch.code
}

// auditWrongCode returns a code of the same shape that isn't code.
func auditWrongCode(code string) string {
	b := []byte(code)
	if b[0] == '9' {
		b[0] = '0'
	} else {
		b[0]++
	}
	return string(b)
}

// Passwordless (emailed code) sign-in: the request, a wrong code, throttling, a blocked account, success.
func TestAuditLoginCode(t *testing.T) {
	testdb.WithTables(t, auditLocalTables, func() {
		t.Setenv("MAIL_TRANSPORT", "log")
		httpapi.InitMailerForTest() // resolve the mailer before code sign-in is switched on below
		base := auditLocalServer(t)
		// request-code needs a "real" transport configured; the mailer is already resolved, so nothing is sent
		t.Setenv("MAIL_TRANSPORT", "smtp")
		t.Setenv("SMTP_HOST", "127.0.0.1")
		status, _ := auditLocalPost(t, base+"/auth/request-code", "", map[string]string{"email": "codey@audit.test"})
		require.Equal(t, http.StatusAccepted, status)
		e := auditOneEvent(t, "auth.login_code.requested")
		assert.Equal(t, audit.ActorAnonymous, e.ActorKind)
		assert.Empty(t, e.ObjectLabel, "no account yet: only the hash")
		assert.Len(t, auditChange(e, "emailSha256"), 16)

		// a wrong code
		code := auditIssueCode(t, "codey@audit.test")
		status, _ = auditLocalPost(t, base+"/auth/verify-code", "", map[string]string{"email": "codey@audit.test", "code": auditWrongCode(code)})
		// respond() maps the ErrForbidden to 403; the entry records what the client actually got
		require.Equal(t, http.StatusForbidden, status)
		e = auditOneEvent(t, "auth.login.failed")
		auditAssertFailure(t, e, "invalid_code", "", http.StatusForbidden)
		assert.Equal(t, "code", auditChange(e, "method"))
		assert.Len(t, auditChange(e, "emailSha256"), 16)

		// the right code: signed in (the account is created on first verify)
		status, body := auditLocalPost(t, base+"/auth/verify-code", "", map[string]string{"email": "codey@audit.test", "code": code})
		require.Equal(t, http.StatusOK, status)
		assert.NotEmpty(t, body["accessToken"])
		e = auditOneEvent(t, "auth.login")
		assert.Equal(t, "codey@audit.test", e.ActorEmail)
		assert.Equal(t, audit.ActorUser, e.ActorKind)
		assert.Equal(t, "code", auditChange(e, "method"))

		// a blocked account with a valid code
		auditSignUp(t, "blocked-code@audit.test", true)
		auditBlock(t, "blocked-code@audit.test")
		code = auditIssueCode(t, "blocked-code@audit.test")
		status, _ = auditLocalPost(t, base+"/auth/verify-code", "", map[string]string{"email": "blocked-code@audit.test", "code": code})
		require.Equal(t, http.StatusForbidden, status)
		var blocked []audit.Entry
		for _, e := range auditEvents(t, "auth.login.failed") {
			if e.ObjectLabel == "blocked-code@audit.test" {
				blocked = append(blocked, e)
			}
		}
		require.Len(t, blocked, 1)
		auditAssertFailure(t, blocked[0], "account_blocked", "blocked-code@audit.test", http.StatusForbidden)
		assert.Equal(t, "code", auditChange(blocked[0], "method"))

		// guessing codes: throttled per client and email
		throttled := false
		for i := 0; i < 12 && !throttled; i++ {
			status, _ = auditLocalPost(t, base+"/auth/verify-code", "", map[string]string{"email": "guess-code@audit.test", "code": "000000"})
			throttled = status == http.StatusTooManyRequests
		}
		require.True(t, throttled)
		e = auditOneEvent(t, "auth.login.throttled")
		auditAssertFailure(t, e, "too_many_attempts", "", http.StatusTooManyRequests)
		assert.Equal(t, "code", auditChange(e, "method"))
		assert.False(t, strings.Contains(auditLogText(t), "guess-code@audit.test"))
	})
}

// auditLogText is the whole log as text (to check what is never stored).
func auditLogText(t *testing.T) string {
	t.Helper()
	conn, err := db.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var s string
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT COALESCE(string_agg(audit_log::text, ' '), '') FROM audit_log").Scan(&s))
	return s
}

