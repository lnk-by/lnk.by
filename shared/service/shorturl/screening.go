package shorturl

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/gofrs/uuid"
	"github.com/lnk.by/shared/netguard"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/service/protection"
	"github.com/lnk.by/shared/service/settings"
	"github.com/lnk.by/shared/service/urlrisk"
	"github.com/lnk.by/shared/utils"
)

// autoModerate records a flagged URL-creation attempt against the submitter's and the org's running
// counters, and auto-blocks the user once they exceed their maxBlockedAttempts entitlement (-1 =
// never). Best-effort: a moderation failure never affects the (already-refused) create path.
func autoModerate(ctx context.Context, orgID, userID *uuid.UUID, reason string) {
	if orgID != nil {
		_, _ = organization.BumpBlocked(ctx, *orgID)
	}
	if userID == nil {
		return // anonymous "quick shorten" has no account to block
	}
	n, err := customer.BumpBlocked(ctx, *userID)
	if err != nil {
		return
	}
	var ent entitlement.Entitlements
	if orgID != nil {
		ent, err = entitlement.ForMember(ctx, *orgID, *userID)
	} else {
		ent, err = entitlement.ForCustomer(ctx, *userID)
	}
	if err != nil {
		return
	}
	if !entitlement.Unlimited(ent.MaxBlockedAttempts) && n >= ent.MaxBlockedAttempts {
		if customer.SetStatus(ctx, *userID, utils.StatusBlocked, fmt.Sprintf("auto-blocked: %d flagged URL submissions (%s)", n, reason)) == nil {
			audit.Log(ctx, audit.Entry{
				Action: "user.auto_blocked", OrgID: orgID, ObjectType: "user", ObjectID: userID.String(),
				Actor:   &audit.Actor{Kind: audit.ActorSystem, System: "urlrisk"},
				Changes: audit.Fields(map[string]any{"status": string(utils.StatusBlocked), "flaggedAttempts": n, "reason": reason}),
			})
		}
	}
}

// screener runs the URL-risk detector chain over shorten targets, built once from the
// environment: the offline heuristic always; Google Web Risk when its API key is set. With a
// paid reputation detector we add a persistent DB cache (tiered behind memory) so repeat/
// popular targets aren't re-billed; heuristics alone are free to recompute, so memory suffices.
var screener = buildScreener()

func buildScreener() *urlrisk.Checker {
	// The heuristic also consults customer-registered protected domains (brand protection).
	detectors := []urlrisk.Detector{urlrisk.Heuristic{Extra: protection.ApprovedBrands}}
	mem := urlrisk.NewMemCache(12*time.Hour, 50000)
	var cache urlrisk.Cache = mem
	if wr, ok := urlrisk.NewWebRiskFromEnv(); ok {
		detectors = append(detectors, wr)
		cache = urlrisk.NewTiered(mem, urlrisk.NewDBCache(12*time.Hour))
	}
	return urlrisk.NewChecker(cache, detectors...)
}

// screeningEnabled reports whether target screening runs. On by default; set URL_SCREENING=off
// to disable (e.g. for local testing with odd URLs).
func screeningEnabled() bool {
	return os.Getenv("URL_SCREENING") != "off"
}

func supportContact() string {
	if s := os.Getenv("SUPPORT_EMAIL"); s != "" {
		return s
	}
	return "support@lnk.by"
}

// screenTargetWith refuses to shorten a target our screening flags as phishing/malware. The
// error is user-facing: it says why and offers an appeal path. We reject at creation (rather
// than warn at redirect) so a known-bad link never lives under our domain — which would get
// the whole domain blocklisted. Protecting our reputation is the point.
//
// The repeat-offender penalty is supplied by the caller: a single create counts every flagged
// submission (autoModerate); a bulk import counts a flagged FILE once, so one messy spreadsheet can't
// auto-block a legitimate user (every flagged row is still logged for review).
func screenTargetWith(ctx context.Context, target string, orgID, userID *uuid.UUID, moderate func(ctx context.Context, orgID, userID *uuid.UUID, reason string)) error {
	// A link points at a web page. What isn't one is refused before the screening, in two ways: a
	// script or local-content scheme is an attack attempt and is counted like a flagged target (it
	// is never a typo); anything else (no https://, mailto:, plain text) is a mistake to correct, so
	// it is a validation error that nobody is penalized for.
	switch targetKind(target) {
	case targetWeb:
	case targetInternal:
		if !settings.Bool(ctx, settings.KeyURLInternalTargets) {
			return notWebTarget{"the target must be a public web address; this one only works inside a private network (a name without a domain, localhost, .local, .internal or a private IP address)"}
		}
		// Allowed: a server inside a company network. The screening judges public-internet links
		// (lookalike domains, raw IPs, reputation lists) and would only flag an intranet's addresses.
		return nil
	case targetHostile:
		return refuse(ctx, target, urlrisk.Verdict{Risk: urlrisk.Suspicious, Scope: urlrisk.ScopeURL, Detector: "scheme",
			Reason: "a link can only point to a web page (http or https)"}, orgID, userID, moderate)
	default:
		return notWebTarget{"the target must be a full web address that starts with https:// or http://"}
	}
	if !screeningEnabled() {
		return nil
	}
	v := screener.Check(ctx, target)
	if !v.Flagged() {
		return nil
	}
	// A superadmin may have overridden this as a false positive → let it through.
	if blocked.IsAllowed(ctx, blocked.KindTarget, target) {
		return nil
	}
	return refuse(ctx, target, v, orgID, userID, moderate)
}

// refuse logs a flagged target and counts it against the submitter, then returns the refusal.
func refuse(ctx context.Context, target string, v urlrisk.Verdict, orgID, userID *uuid.UUID, moderate func(ctx context.Context, orgID, userID *uuid.UUID, reason string)) error {
	// Log the block for superadmin review (attributed to the submitter + org) and as an event of the
	// platform-wide fraud trend, count it against the submitter + org, and auto-block a repeat
	// offender; then refuse.
	_ = blocked.Record(ctx, blocked.KindTarget, target, v.Reason, v.Detector, orgID, userID)
	if userID != nil { // a signed-in submitter; anonymous attempts are only in the moderation queue (volume)
		audit.Log(ctx, audit.Entry{
			Action: "link.flagged", OrgID: orgID, ObjectType: "link", ObjectLabel: target, Result: audit.ResultFailure,
			Changes: audit.Fields(map[string]any{"target": target, "reason": v.Reason, "detector": v.Detector}),
		})
	}
	moderate(ctx, orgID, userID, v.Reason)
	return fmt.Errorf(
		"%w: we can't shorten this link — %s. If you believe this is a mistake, email %s to appeal",
		service.ErrUnsafeURL, v.Reason, supportContact())
}

// notWebTarget is a target the rules refuse as a mistake (not a public web address). It is a
// validation error (400, the message as is) that a bulk import reports as CodeInvalidURL, like the
// targets its own pre-check refuses.
type notWebTarget struct{ msg string }

func (e notWebTarget) Error() string { return service.ErrValidation.Error() + ": " + e.msg }
func (notWebTarget) Unwrap() error   { return service.ErrValidation }

type targetClass int

const (
	targetWeb      targetClass = iota // http(s) on a public host: goes on to the risk screening
	targetInternal                    // http(s) on a host only a private network reaches (the url.internal_targets setting)
	targetHostile                     // a scheme that runs script or shows local content
	targetInvalid                     // anything else: a mistake, not an attack
)

// internalSuffixes are names that never resolve on the public internet: reserved for loopback and
// local networks (RFC 6761, 6762, 8375) or in common use for them.
var internalSuffixes = []string{"localhost", "local", "internal", "intranet", "lan", "home.arpa", "corp", "home", "localdomain"}

// hostileSchemes run code or show content that isn't a web page when a browser opens them; no one
// shortens one by accident. Matching the scheme alone also catches javascript://host%0A... tricks,
// which parse with a host.
var hostileSchemes = map[string]bool{
	"javascript": true, "vbscript": true, "data": true, "file": true, "blob": true,
	"filesystem": true, "view-source": true, "jar": true,
}

func targetKind(raw string) targetClass {
	raw = strings.TrimSpace(raw)
	// The scheme is what precedes the first ':', whether or not the rest parses: a browser treats
	// "javascript:..." as script however malformed the rest is.
	if i := strings.IndexByte(raw, ':'); i > 0 && hostileSchemes[strings.ToLower(raw[:i])] {
		return targetHostile
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return targetInvalid
	}
	if s := strings.ToLower(u.Scheme); s != "http" && s != "https" {
		return targetInvalid
	}
	return hostKind(u.Hostname())
}

// hostKind sorts an http(s) target's host: a public IP or a domain name with a plausible top-level
// domain is on the internet; a private IP, a name without a dot or an internal-only suffix is not; a
// name whose last label can't be a top-level domain (example.123, foo.c) is a mistake. Whether the
// domain exists is not checked: a lookup would make shortening slow and flaky, and a link may be made
// before its domain goes live.
func hostKind(host string) targetClass {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip := net.ParseIP(host); ip != nil {
		if netguard.IsPublicIP(ip) {
			return targetWeb
		}
		return targetInternal
	}
	labels := strings.Split(host, ".")
	if len(labels) == 1 {
		return targetInternal // http://wiki, http://xxx
	}
	for _, suf := range internalSuffixes {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return targetInternal
		}
	}
	if !plausibleTLD(labels[len(labels)-1]) {
		return targetInvalid
	}
	return targetWeb
}

// plausibleTLD: two or more letters, or an internationalized one in its xn-- form. Unicode letters
// pass as well, since a target may be typed with a native-script TLD (.рф, .中国).
func plausibleTLD(tld string) bool {
	if strings.HasPrefix(tld, "xn--") && len(tld) > 4 {
		return true
	}
	n := 0
	for _, r := range tld {
		if !unicode.IsLetter(r) {
			return false
		}
		n++
	}
	return n >= 2
}

// MonitorableHost reports whether host may be health-checked (docs/LINK_HEALTH.md): a public web host, or an
// internal one when the platform allows internal link targets (url.internal_targets).
func MonitorableHost(ctx context.Context, host string) bool {
	switch hostKind(host) {
	case targetWeb:
		return true
	case targetInternal:
		return settings.Bool(ctx, settings.KeyURLInternalTargets)
	}
	return false
}

// ScreenTarget is the create-time target screening for a link update that changes its target.
func ScreenTarget(ctx context.Context, target string, orgID, userID *uuid.UUID) error {
	return screenTargetWith(ctx, target, orgID, userID, autoModerate)
}

// screenCustomKey blocks a custom short code that a brand has reserved (approved protection),
// unless the creating org is the one that reserved it. Prevents impersonation like a stranger
// registering 302.ws/cnn. Ownerless (anonymous) creates can never use a reserved code.
func screenCustomKey(ctx context.Context, key string, orgID *uuid.UUID) error {
	if key == "" {
		return nil
	}
	owner, protectedCode, err := protection.LookupShortcode(ctx, key)
	if err != nil {
		return err
	}
	if !protectedCode {
		return nil
	}
	if orgID != nil && *orgID == owner {
		return nil // the brand owner may use its own reserved code
	}
	if blocked.IsAllowed(ctx, blocked.KindShortcode, key) {
		return nil // superadmin override
	}
	_ = blocked.Record(ctx, blocked.KindShortcode, key, "reserved by a brand", "reservation", orgID, nil)
	return fmt.Errorf("%w: the short code %q is reserved by its brand owner and can't be used", service.ErrForbidden, key)
}
