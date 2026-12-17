// Package mailer sends transactional email (verify-your-email, reset-your-password) with a pluggable
// transport chosen by MAIL_TRANSPORT:
//
//	log  (default) — prints the message (and any link) to the server log. Right for local dev and for
//	                 a self-hoster who hasn't configured email yet; callers treat this as "no real
//	                 mailer" and auto-verify so nobody is locked out.
//	smtp           — standard SMTP (SMTP_HOST/PORT/USER/PASS, MAIL_FROM). AWS SES is reached this way
//	                 too — point it at email-smtp.<region>.amazonaws.com with SES SMTP credentials, so
//	                 no AWS SDK dependency is needed here.
package mailer

import (
	"context"
	"fmt"
	"log/slog"
	"net/smtp"
	"os"
	"strings"
)

// Mailer sends one message. Implementations must be safe for concurrent use.
type Mailer interface {
	Send(ctx context.Context, to, subject, text, html string) error
}

// FromEnv builds the configured Mailer. Defaults to the log transport.
func FromEnv() Mailer {
	switch strings.ToLower(os.Getenv("MAIL_TRANSPORT")) {
	case "smtp":
		return &smtpMailer{
			host: os.Getenv("SMTP_HOST"),
			port: envOr("SMTP_PORT", "587"),
			user: os.Getenv("SMTP_USER"),
			pass: os.Getenv("SMTP_PASS"),
			from: envOr("MAIL_FROM", "no-reply@lnk.by"),
		}
	default:
		return LogMailer{}
	}
}

// HasRealTransport reports whether a non-log transport is configured — used to decide whether email
// verification is required (real transport) or bypassed (self-host without email).
func HasRealTransport() bool {
	return strings.EqualFold(os.Getenv("MAIL_TRANSPORT"), "smtp") && os.Getenv("SMTP_HOST") != ""
}

// LogMailer writes the message to the server log instead of sending it.
type LogMailer struct{}

func (LogMailer) Send(_ context.Context, to, subject, text, _ string) error {
	slog.Info("mailer(log): would send email", "to", to, "subject", subject, "body", text)
	return nil
}

type smtpMailer struct{ host, port, user, pass, from string }

func (m *smtpMailer) Send(_ context.Context, to, subject, text, html string) error {
	if m.host == "" {
		return fmt.Errorf("SMTP_HOST is not set")
	}
	msg := buildMIME(m.from, to, subject, text, html)
	addr := m.host + ":" + m.port
	var a smtp.Auth
	if m.user != "" {
		a = smtp.PlainAuth("", m.user, m.pass, m.host)
	}
	return smtp.SendMail(addr, a, m.from, []string{to}, msg)
}

// buildMIME assembles a multipart/alternative message (plain + optional HTML).
func buildMIME(from, to, subject, text, html string) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	if html == "" {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
		b.WriteString(text)
		return []byte(b.String())
	}
	const boundary = "lnkby-boundary-7f3a"
	b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n")
	b.WriteString("--" + boundary + "\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + text + "\r\n")
	b.WriteString("--" + boundary + "\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n" + html + "\r\n")
	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
