package stats

import (
	"context"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofrs/uuid"

	"github.com/lnk.by/shared/db"
)

// Flows: where a visit went next from a router or a landing page (docs/FLOWS.md). Recorded as raw rows like
// every other statistic (docs/CLICK_EVENTS.md):
//   - click_event rows carry how the visitor got to the link (from_router, from_page) and where the link took
//     them (to_router, to_page). A router hop is a click row of the link the router picked.
//   - exit_event rows are the exits that are not clicks of a short link: a page's other links (its beacon)
//     and a router's password-protected branch.

// Source kinds: what the visitor was on.
const (
	SourceRouter = "router" // an auto router picked the next link inside the redirect
	SourcePage   = "page"   // a visitor clicked an exit of a landing page
)

// Exit kinds: where the visitor went.
const (
	ExitLink = "link" // a short link (the exit id is its key)
	ExitURL  = "url"  // anything else a page links to: tel:, mailto:, a messenger, a plain URL
)

// FromParam is the query parameter a page adds to its short-link exits: ?from=p.<page id>. The redirect
// consumes it (it is never forwarded to the target) and records the click as an exit of that page.
const FromParam = "from"

// fromPagePrefix is the only source a client may claim: router hops are recorded server-side only.
const fromPagePrefix = "p."

// maxExitIDLen bounds a stored exit id (the column allows 255).
const maxExitIDLen = 255

// maxLabelLen bounds a stored exit label (in runes; the column allows 64 characters).
const maxLabelLen = 64

// Hop is one router step the redirect took after the clicked link: Router picked the short link Key.
type Hop struct {
	Router uuid.UUID `json:"router"`
	Key    string    `json:"key"`
	Label  string    `json:"label,omitempty"` // the branch label, kept on a protected hop's exit row
	// ToRouter is the router Key went through in turn (a chain), ToPage the landing page it opened.
	ToRouter *uuid.UUID `json:"toRouter,omitempty"`
	ToPage   *uuid.UUID `json:"toPage,omitempty"`
	// Protected: Key is password-protected, so the visitor was sent to the link itself (/go/<key>). Its click
	// is recorded when it opens, so the hop is an exit_event row, not a click row.
	Protected bool `json:"protected,omitempty"`
}

// ParseFrom reads a ?from= tag: only "p.<page uuid>" is accepted (nil otherwise). The page is validated
// against the clicked link's org when the click is recorded (insertSQL).
func ParseFrom(v string) *uuid.UUID {
	rest, ok := strings.CutPrefix(strings.TrimSpace(v), fromPagePrefix)
	if !ok {
		return nil
	}
	id, err := uuid.FromString(rest)
	if err != nil || id == uuid.Nil {
		return nil
	}
	return &id
}

// hopStmts records the router hops after the click c: a click row of each picked link (the same visitor,
// time and campaign tags; the QR code and the page tag belong to the entry link), or, for a protected
// link, an exit row of the router (humans only, like every exit row).
func hopStmts(c Click, hops []Hop) []db.Stmt {
	var stmts []db.Stmt
	for _, h := range hops {
		if h.Protected {
			if !c.Bot {
				stmts = append(stmts, exitStmt(c.TS, SourceRouter, h.Router, ExitLink, h.Key, h.Label))
			}
			continue
		}
		hop := c
		hop.Key, hop.QR, hop.FromPage, hop.ClickID = h.Key, nil, nil, nil // the click id belongs to the entry click
		router := h.Router
		hop.FromRouter, hop.ToRouter, hop.ToPage = &router, h.ToRouter, h.ToPage
		stmts = append(stmts, insertStmt(hop))
	}
	return stmts
}

// exitSQL inserts one exit_event row; the organization is the source's own. Arguments: $1 ts, $2 source
// kind, $3 source id, $4 exit kind, $5 exit id, $6 label.
const exitSQL = `INSERT INTO exit_event (ts, org_id, src_kind, src_id, exit_kind, exit_id, label)
SELECT $1, CASE $2::text WHEN '` + SourceRouter + `' THEN (SELECT organization_id FROM router WHERE id = $3)
	ELSE (SELECT organization_id FROM landingpage WHERE id = $3) END, $2::text, $3, $4, $5, NULLIF($6, '')`

func exitStmt(ts time.Time, srcKind string, src uuid.UUID, exitKind, exitID, label string) db.Stmt {
	return db.Stmt{SQL: exitSQL, Args: []any{ts.UTC(), srcKind, src, exitKind, truncate(exitID, maxExitIDLen), cleanLabel(label)}}
}

// RecordPageExit records a page exit reported by the page's beacon (an exit that is not a short link). The
// caller has loaded the page (so it exists and is active) and filtered bots.
func RecordPageExit(ctx context.Context, page uuid.UUID, exitID, label string, at time.Time) error {
	return execPartitioned(ctx, at, []db.Stmt{exitStmt(at, SourcePage, page, ExitURL, exitID, label)})
}

// allowedExitSchemes are the link kinds a page exit can be. Anything else (javascript:, data:, …) is
// ignored.
var allowedExitSchemes = map[string]bool{
	"http": true, "https": true, "tel": true, "mailto": true, "sms": true, "viber": true, "facetime": true,
	"whatsapp": true, "tg": true, "skype": true, "msteams": true, "slack": true, "geo": true, "maps": true,
}

// NormalizeExit turns a beacon's exit identity into the stored exit id: "id:<id>" when the item has a
// stable id, else the link itself with a lower-cased scheme and host (a bare trailing "/" dropped).
// ok=false: not a countable exit.
func NormalizeExit(id, href string) (string, bool) {
	if id = Sanitize(id); id != "" {
		return truncate("id:"+id, maxExitIDLen), true
	}
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.Scheme == "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if !allowedExitSchemes[scheme] {
		return "", false
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	if scheme == "http" || scheme == "https" {
		if u.Host == "" {
			return "", false
		}
		if u.Path == "/" {
			u.Path = ""
		}
	}
	return truncate(u.String(), maxExitIDLen), true
}

// cleanLabel keeps a display label printable and short.
func cleanLabel(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	r := []rune(s)
	if len(r) > maxLabelLen {
		r = r[:maxLabelLen]
	}
	return string(r)
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
