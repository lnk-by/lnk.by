// Package send turns a transformed body into an HTTP request for a destination, signs generic
// webhooks, sends it and classifies the answer (success / retry later / give up).
package send

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Header names of generic webhooks.
const (
	HeaderSignature = "Lnkby-Signature"
	HeaderEvent     = "Lnkby-Event"
	HeaderEventType = "Lnkby-Event-Type"
	HeaderDelivery  = "Lnkby-Delivery"
	UserAgent       = "lnk.by-notifications/1.0"
)

// MaxHeaders caps a target's custom headers.
const MaxHeaders = 20

// ExcerptLength caps the response text kept in the delivery log.
const ExcerptLength = 500

// Target is where a subscription delivers. Which fields matter depends on the preset.
type Target struct {
	URL      string            `json:"url,omitempty"`      // generic, slack, discord, teams
	Method   string            `json:"method,omitempty"`   // generic: POST (default), PUT or PATCH
	Headers  map[string]string `json:"headers,omitempty"`  // generic: extra headers
	BotToken string            `json:"botToken,omitempty"` // telegram
	ChatID   string            `json:"chatId,omitempty"`   // telegram
}

var (
	telegramToken = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,100}$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{4,64})$`)
	headerName    = regexp.MustCompile(`^[A-Za-z0-9!#$%&'*+.^_|~-]{1,64}$`)
	reservedHdr   = map[string]bool{"host": true, "content-length": true, "transfer-encoding": true, "connection": true}
)

// Validate checks a target for a preset (on save).
func (t Target) Validate(preset string) error {
	switch preset {
	case "telegram":
		if !telegramToken.MatchString(t.BotToken) {
			return errors.New("telegram needs a bot token like 123456789:AA… (from @BotFather)")
		}
		if !telegramChat.MatchString(t.ChatID) {
			return errors.New("telegram needs a chat id (a number like -1001234567890, or @channelname)")
		}
		return nil
	case "slack", "discord", "teams":
		u, err := url.Parse(strings.TrimSpace(t.URL))
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return fmt.Errorf("%s needs its https webhook URL", preset)
		}
		return nil
	case "generic":
		u, err := url.Parse(strings.TrimSpace(t.URL))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errors.New("the webhook URL must be an http(s) URL")
		}
		switch strings.ToUpper(t.Method) {
		case "", http.MethodPost, http.MethodPut, http.MethodPatch:
		default:
			return errors.New("the method must be POST, PUT or PATCH")
		}
		if len(t.Headers) > MaxHeaders {
			return fmt.Errorf("at most %d headers", MaxHeaders)
		}
		for k, v := range t.Headers {
			if !headerName.MatchString(k) || reservedHdr[strings.ToLower(k)] || strings.HasPrefix(strings.ToLower(k), "lnkby-") {
				return fmt.Errorf("header %q can't be set", k)
			}
			if strings.ContainsAny(v, "\r\n") || len(v) > 4096 {
				return fmt.Errorf("header %q has an invalid value", k)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown preset %q", preset)
}

// Envelope ids for the generic headers.
type Meta struct {
	EventID    string
	EventType  string
	DeliveryID string
	Secret     string // signing secret (generic only)
}

// Request is a ready-to-send HTTP request.
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
}

// TelegramAPI is the Bot API base (tests point it at a local server).
var TelegramAPI = "https://api.telegram.org"

// Build makes the request of a subscription delivery.
func Build(preset string, t Target, body []byte, m Meta, now time.Time) (*Request, error) {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", UserAgent)
	r := &Request{Method: http.MethodPost, URL: strings.TrimSpace(t.URL), Header: h, Body: body}
	switch preset {
	case "telegram":
		r.URL = strings.TrimRight(TelegramAPI, "/") + "/bot" + t.BotToken + "/sendMessage"
	case "generic":
		if meth := strings.ToUpper(strings.TrimSpace(t.Method)); meth != "" {
			r.Method = meth
		}
		for k, v := range t.Headers {
			h.Set(k, v)
		}
		h.Set(HeaderEvent, m.EventID)
		h.Set(HeaderEventType, m.EventType)
		h.Set(HeaderDelivery, m.DeliveryID)
		if m.Secret != "" {
			h.Set(HeaderSignature, Sign(m.Secret, now.Unix(), body))
		}
	case "slack", "discord", "teams":
	default:
		return nil, fmt.Errorf("unknown preset %q", preset)
	}
	return r, nil
}

// Sign returns the Lnkby-Signature value: t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">.
func Sign(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%d.", ts)
	_, _ = mac.Write(body)
	return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// Verify checks a Lnkby-Signature header against a body, accepting timestamps within tolerance of now.
// It is what a receiver does; kept here for tests and as the reference implementation.
func Verify(secret, header string, body []byte, now time.Time, tolerance time.Duration) bool {
	var ts int64
	var sigs []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts, _ = strconv.ParseInt(v, 10, 64)
		case "v1":
			sigs = append(sigs, v)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return false
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return false
	}
	want := Sign(secret, ts, body)
	_, wantHex, _ := strings.Cut(want, ",v1=")
	for _, s := range sigs {
		if hmac.Equal([]byte(s), []byte(wantHex)) {
			return true
		}
	}
	return false
}

// Relay is a landing page's own form relay: its Submit URL, method and "Key: Value" header lines.
type Relay struct {
	URL     string `json:"url"`
	Method  string `json:"method,omitempty"`
	Headers string `json:"headers,omitempty"`
}

// BuildRelay makes the form-relay request exactly as the synchronous relay used to: GET sends the fields
// as query parameters; POST (default) sends them form-encoded, or as JSON when the configured headers
// include Content-Type: application/json (one value → string, several → list).
func BuildRelay(r Relay, fields map[string]any) (*Request, error) {
	u, err := url.Parse(strings.TrimSpace(r.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("invalid submit URL")
	}
	method := strings.ToUpper(strings.TrimSpace(r.Method))
	if method == "" {
		method = http.MethodPost
	}
	headers := ParseHeaderLines(r.Headers)
	values := url.Values{}
	for k, v := range fields {
		switch x := v.(type) {
		case string:
			values.Add(k, x)
		case []any:
			for _, e := range x {
				values.Add(k, fmt.Sprint(e))
			}
		case []string:
			for _, e := range x {
				values.Add(k, e)
			}
		default:
			values.Add(k, fmt.Sprint(x))
		}
	}
	req := &Request{Method: method, Header: headers}
	if method == http.MethodGet {
		q := u.Query()
		for k, vs := range values {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	} else if strings.Contains(strings.ToLower(headers.Get("Content-Type")), "application/json") {
		m := make(map[string]any, len(values))
		for k, vs := range values {
			if len(vs) == 1 {
				m[k] = vs[0]
			} else {
				m[k] = vs
			}
		}
		req.Body, _ = json.Marshal(m)
	} else {
		req.Body = []byte(values.Encode())
		if headers.Get("Content-Type") == "" {
			headers.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	req.URL = u.String()
	return req, nil
}

// ParseHeaderLines turns "Key: Value" lines into headers; blank lines and lines without a colon are skipped.
func ParseHeaderLines(raw string) http.Header {
	h := http.Header{}
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		i := strings.IndexByte(ln, ':')
		if i <= 0 {
			continue
		}
		if k := strings.TrimSpace(ln[:i]); k != "" {
			h.Add(k, strings.TrimSpace(ln[i+1:]))
		}
	}
	return h
}

// Outcome classifies an attempt.
type Outcome int

const (
	Success   Outcome = iota // 2xx
	Retry                    // network error, timeout, 408, 429, 5xx
	Permanent                // any other answer: retrying won't help
)

// Result is one attempt's outcome, for the delivery log.
type Result struct {
	Outcome    Outcome
	StatusCode int           // 0 when no answer
	Error      string        // what went wrong ("" on success)
	Excerpt    string        // the start of the response body
	Duration   time.Duration // request time
	RetryAfter time.Duration // the receiver's Retry-After (429/503), 0 if none
}

// Do sends a request and classifies the answer.
func Do(ctx context.Context, client *http.Client, r *Request, now func() time.Time) Result {
	start := time.Now()
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return Result{Outcome: Permanent, Error: "invalid request: " + redact(err.Error(), r.URL)}
	}
	for k, vs := range r.Header {
		req.Header[http.CanonicalHeaderKey(k)] = vs
	}
	resp, err := client.Do(req)
	res := Result{Duration: time.Since(start)}
	if err != nil {
		res.Outcome, res.Error = Retry, redact(err.Error(), r.URL)
		return res
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	res.Duration = time.Since(start)
	res.StatusCode = resp.StatusCode
	res.Excerpt = excerpt(raw)
	switch c := resp.StatusCode; {
	case c >= 200 && c < 300:
		res.Outcome = Success
		return res
	case c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500:
		res.Outcome = Retry
		if c == http.StatusTooManyRequests || c == http.StatusServiceUnavailable {
			res.RetryAfter = RetryAfter(resp.Header.Get("Retry-After"), now())
		}
	default:
		res.Outcome = Permanent
	}
	res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	return res
}

// RetryAfter parses a Retry-After header (seconds or an HTTP date); 0 when absent or invalid.
func RetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if s, err := strconv.ParseFloat(v, 64); err == nil {
		if s <= 0 {
			return 0
		}
		return time.Duration(s * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// redact keeps a URL's secrets (a Telegram bot token, a webhook path) out of logged errors.
func redact(msg, rawURL string) string {
	if rawURL != "" {
		msg = strings.ReplaceAll(msg, rawURL, MaskURL(rawURL))
		if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
			msg = strings.ReplaceAll(msg, u.Path, "/…")
		}
	}
	return msg
}

// MaskURL shows only the scheme and host of a URL whose path or query may be a secret.
func MaskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "…"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

func excerpt(b []byte) string {
	s := strings.TrimSpace(string(b))
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if r := []rune(s); len(r) > ExcerptLength {
		s = string(r[:ExcerptLength]) + "…"
	}
	return s
}
