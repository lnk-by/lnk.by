package mailer

import (
	"mime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A line break in user text that ends up in a header (a referral invitation's subject carries the
// referrer's name) must not start a header of its own or end the headers early.
func TestBuildMIMEHeaderInjection(t *testing.T) {
	name := "Eve\r\nBcc: victim@x.test\r\nFrom: ceo@bank.test\r\n\r\n--fake"
	msg := string(buildMIME("from@x.test", "to@x.test\nCc: more@x.test", name+" invites you to lnk.by", "body", "<p>body</p>"))
	headers, _, ok := strings.Cut(msg, "\r\n\r\n")
	require.True(t, ok)

	lines := strings.Split(headers, "\r\n")
	froms := 0
	for _, l := range lines {
		assert.NotRegexp(t, `^(?i)(bcc|cc):`, l, "an injected header")
		if strings.HasPrefix(l, "From:") {
			froms++
		}
	}
	assert.Equal(t, 1, froms, "exactly one From")
	assert.Len(t, lines, 5, "From, To, Subject, MIME-Version, Content-Type: one line each")

	var subject string
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, "Subject: "); ok {
			subject = v
		}
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(subject)
	require.NoError(t, err)
	assert.Equal(t, "Eve  Bcc: victim@x.test  From: ceo@bank.test    --fake invites you to lnk.by", decoded)
	assert.Contains(t, lines, "To: to@x.test Cc: more@x.test")
}

func TestBuildMIMEEncodesNonASCIISubject(t *testing.T) {
	msg := string(buildMIME("from@x.test", "to@x.test", "Шалом from דנה", "body", ""))
	headers, _, _ := strings.Cut(msg, "\r\n\r\n")
	for _, r := range headers {
		require.Less(t, r, rune(0x80), "headers are 7-bit")
	}
	_, enc, _ := strings.Cut(headers, "Subject: ")
	enc, _, _ = strings.Cut(enc, "\r\n")
	decoded, err := new(mime.WordDecoder).DecodeHeader(enc)
	require.NoError(t, err)
	assert.Equal(t, "Шалом from דנה", decoded)
}

// A body can't close a MIME part early by containing the boundary: it differs per message.
func TestBuildMIMEBoundaryPerMessage(t *testing.T) {
	boundaryOf := func(msg string) string {
		_, rest, _ := strings.Cut(msg, `boundary="`)
		b, _, _ := strings.Cut(rest, `"`)
		return b
	}
	a := boundaryOf(string(buildMIME("f@x", "t@x", "s", "a", "<p>a</p>")))
	b := boundaryOf(string(buildMIME("f@x", "t@x", "s", "a", "<p>a</p>")))
	require.NotEmpty(t, a)
	assert.NotEqual(t, a, b)
}
