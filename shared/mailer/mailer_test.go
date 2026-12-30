package mailer

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearEnv blanks every variable FromEnv reads, so a developer's shell can't leak into the test.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"MAIL_TRANSPORT", "SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASS", "MAIL_FROM"} {
		t.Setenv(k, "")
	}
}

func TestFromEnvDefaultsToLog(t *testing.T) {
	for _, transport := range []string{"", "log", "sendgrid"} {
		clearEnv(t)
		t.Setenv("MAIL_TRANSPORT", transport)
		assert.IsType(t, LogMailer{}, FromEnv(), "MAIL_TRANSPORT=%q", transport)
	}
}

func TestFromEnvSMTP(t *testing.T) {
	clearEnv(t)
	t.Setenv("MAIL_TRANSPORT", "SMTP") // case-insensitive
	t.Setenv("SMTP_HOST", "mail.example.test")

	m, ok := FromEnv().(*smtpMailer)
	require.True(t, ok)
	assert.Equal(t, smtpMailer{host: "mail.example.test", port: "587", from: "no-reply@lnk.by"}, *m, "port/from defaults")

	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("SMTP_USER", "u")
	t.Setenv("SMTP_PASS", "p")
	t.Setenv("MAIL_FROM", "hello@example.test")
	m, ok = FromEnv().(*smtpMailer)
	require.True(t, ok)
	assert.Equal(t, smtpMailer{host: "mail.example.test", port: "2525", user: "u", pass: "p", from: "hello@example.test"}, *m)
}

func TestHasRealTransport(t *testing.T) {
	cases := []struct {
		transport, host string
		want            bool
	}{
		{"", "", false},
		{"log", "mail.example.test", false},
		{"smtp", "", false}, // smtp without a host is not usable → verification stays bypassed
		{"smtp", "mail.example.test", true},
		{"Smtp", "mail.example.test", true},
	}
	for _, c := range cases {
		clearEnv(t)
		t.Setenv("MAIL_TRANSPORT", c.transport)
		t.Setenv("SMTP_HOST", c.host)
		assert.Equal(t, c.want, HasRealTransport(), "transport=%q host=%q", c.transport, c.host)
	}
}

// The log transport must never fail (callers treat it as "no real mailer") and must log the
// recipient, subject and plain body so a self-hoster can copy a link out of the server log.
func TestLogMailerSend(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	err := LogMailer{}.Send(context.Background(), "to@example.test", "Verify", "open https://x.test/v?t=1", "<p>html</p>")
	require.NoError(t, err)
	out := buf.String()
	assert.Contains(t, out, "to@example.test")
	assert.Contains(t, out, "Verify")
	assert.Contains(t, out, "https://x.test/v?t=1")
	assert.NotContains(t, out, "<p>html</p>", "the HTML alternative is not logged")
}

// Without SMTP_HOST, Send fails fast instead of dialing anything.
func TestSMTPSendRequiresHost(t *testing.T) {
	err := (&smtpMailer{port: "587", from: "a@b.test"}).Send(context.Background(), "to@b.test", "s", "t", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SMTP_HOST")
}

func TestBuildMIMEPlain(t *testing.T) {
	msg := string(buildMIME("from@x.test", "to@x.test", "Hi", "plain body", ""))
	headers, body, ok := strings.Cut(msg, "\r\n\r\n")
	require.True(t, ok, "headers end with a blank CRLF line")
	assert.Equal(t, []string{
		"From: from@x.test",
		"To: to@x.test",
		"Subject: Hi",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
	}, strings.Split(headers, "\r\n"))
	assert.Equal(t, "plain body", body)
	assert.NotContains(t, msg, "multipart")
}

func TestBuildMIMEMultipart(t *testing.T) {
	msg := string(buildMIME("from@x.test", "to@x.test", "Hi", "plain body", "<b>html</b>"))
	headers, body, ok := strings.Cut(msg, "\r\n\r\n")
	require.True(t, ok)
	// The boundary is read from the header, not assumed: it may vary per message.
	_, rest, ok := strings.Cut(headers, `Content-Type: multipart/alternative; boundary="`)
	require.True(t, ok, "multipart content type")
	boundary, _, ok := strings.Cut(rest, `"`)
	require.True(t, ok)
	require.NotEmpty(t, boundary)

	parts := strings.Split(body, "--"+boundary)
	// "", plain part, html part, closing "--\r\n"
	require.Len(t, parts, 4)
	assert.Empty(t, parts[0])
	assert.Equal(t, "\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nplain body\r\n", parts[1], "plain part comes first (least preferred)")
	assert.Equal(t, "\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n<b>html</b>\r\n", parts[2])
	assert.Equal(t, "--\r\n", parts[3], "closing delimiter")
}

func TestEnvOr(t *testing.T) {
	t.Setenv("LNKBY_MAILER_TEST_KEY", "")
	assert.Equal(t, "def", envOr("LNKBY_MAILER_TEST_KEY", "def"))
	t.Setenv("LNKBY_MAILER_TEST_KEY", "set")
	assert.Equal(t, "set", envOr("LNKBY_MAILER_TEST_KEY", "def"))
}
