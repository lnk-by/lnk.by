package httpapi

import (
	"net/http"

	"github.com/lnk.by/shared/service/audit"
)

// Test hooks for the audit tests (package httpapi_test). They swap process-wide state, so callers restore
// it with the returned func.

// SetAuditStoreForTest replaces the archive store (AUDIT_ARCHIVE is otherwise read once per process).
func SetAuditStoreForTest(s audit.Store, err error) (restore func()) {
	prev := auditStore
	auditStore = func() (audit.Store, error) { return s, err }
	return func() { auditStore = prev }
}

// SetOAuthTransportForTest routes the OAuth layer's outgoing calls (token exchange, userinfo) through rt.
func SetOAuthTransportForTest(rt http.RoundTripper) (restore func()) {
	prev := oauthHTTP
	oauthHTTP = &http.Client{Transport: rt, Timeout: prev.Timeout}
	return func() { oauthHTTP = prev }
}

// InitMailerForTest resolves the transactional mailer now (from the current environment), so a test that
// later sets MAIL_TRANSPORT to reach code paths gated on it doesn't make the process send real mail.
func InitMailerForTest() { _ = appMailer() }
