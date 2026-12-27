package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/localauth"
)

// Sign-in events (docs/AUDIT.md): platform-level entries for logins (password, one-time code, OAuth, dev),
// failed logins, throttling, logout, password reset and email verification. A failed attempt names the
// account only when the email belongs to one; otherwise only a hash of what was typed is kept (no arbitrary
// input in the log). The client IP is always recorded.

// authSuccess records an event of a signed-in (or just signed-up) account.
func authSuccess(c *gin.Context, action string, id uuid.UUID, email string, fields map[string]any) {
	uid := id
	audit.Log(context.WithoutCancel(c.Request.Context()), audit.Entry{
		Action: action, ObjectType: "user", ObjectID: id.String(), ObjectLabel: email,
		Actor:   &audit.Actor{Kind: audit.ActorUser, UserID: &uid, Email: email},
		Changes: audit.Fields(fields), HTTPStatus: c.Writer.Status(),
	})
}

// authFailure records a failed attempt for whatever email was typed.
func authFailure(c *gin.Context, action, attemptedEmail, reason string, status int, fields map[string]any) {
	ctx := context.WithoutCancel(c.Request.Context())
	if c.Writer.Written() {
		status = c.Writer.Status() // what the caller actually got
	}
	e := audit.Entry{
		Action: action, ObjectType: "user", Result: audit.ResultFailure, HTTPStatus: status,
		Actor: &audit.Actor{Kind: audit.ActorAnonymous},
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["reason"] = reason
	if email := strings.TrimSpace(attemptedEmail); email != "" {
		if acc, err := localauth.ByEmail(ctx, email); err == nil && acc != nil {
			e.ObjectID, e.ObjectLabel = acc.ID.String(), acc.Email
		} else {
			fields["emailSha256"] = emailHash(email)
		}
	}
	e.Changes = audit.Fields(fields)
	audit.Log(ctx, e)
}

// emailHash identifies repeated attempts at the same unknown email without storing it.
func emailHash(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:8])
}

// authRequested records a request made before signing in (a password-reset link, a sign-in code): by
// nobody, about the account when the email has one, otherwise about the email's hash only.
func authRequested(c *gin.Context, action, email string) {
	ctx := context.WithoutCancel(c.Request.Context())
	e := audit.Entry{Action: action, ObjectType: "user", Actor: &audit.Actor{Kind: audit.ActorAnonymous}, HTTPStatus: c.Writer.Status()}
	if acc, err := localauth.ByEmail(ctx, email); err == nil && acc != nil {
		e.ObjectID, e.ObjectLabel = acc.ID.String(), acc.Email
	} else {
		e.Changes = audit.Fields(map[string]any{"emailSha256": emailHash(email)})
	}
	audit.Log(ctx, e)
}
