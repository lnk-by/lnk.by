package shorturl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/landingpage"
	"github.com/lnk.by/shared/service/linkpassword"
	"github.com/lnk.by/shared/service/utm"
	"github.com/lnk.by/shared/service/visitorlang"
	"github.com/lnk.by/shared/utils"
)

type ShortURL struct {
	Key            string       `json:"key"`
	Target         string       `json:"target"`
	ValidFrom      time.Time    `json:"validFrom"`
	ValidUntil     time.Time    `json:"validUntil"`
	CampaignID     *uuid.UUID   `json:"campaignId"`
	OrganizationID *uuid.UUID   `json:"organizationId"`
	CustomerID     *uuid.UUID   `json:"customerId"`
	Status         utils.Status `json:"status"`
	TotalLimit     int          `json:"totalLimit"`
	DailyLimit     int          `json:"dailyLimit"`
	HourlyLimit    int          `json:"hourlyLimit"`
	LandingPageID  *uuid.UUID   `json:"landingPageId"`
	// RouterID resolves the link through a router (transparent station); read-only here (set via a
	// dedicated attach endpoint, so a normal create/update never touches it). Precedence over page.
	RouterID *uuid.UUID `json:"routerId"`
	// UTMPassthrough forwards the click's utm_* (and a QR scan's qr=<ref>) to the target:
	// "inherit" (the org default), "on" or "off". Omitted on update = unchanged. See docs/UTM.md.
	UTMPassthrough Passthrough `json:"utmPassthrough"`
	// forwardParams is the EFFECTIVE passthrough (per-link override, else the org default, else off),
	// resolved by the read queries so the redirect needn't look the org up.
	forwardParams bool
	// ConversionTracking appends lnk_cid=<click id> to the target so the customer's site can report leads and
	// sales back (docs/CONVERSIONS.md): "inherit" (the org default), "on" or "off". Omitted on update =
	// unchanged.
	ConversionTracking Passthrough `json:"conversionTracking"`
	// tracksConversions is the EFFECTIVE setting (per-link override, else the org default, else off), resolved
	// by the read queries like forwardParams.
	tracksConversions bool
	// HasPassword reports whether the link is password-protected (docs/LINK_PASSWORD.md). Read-only:
	// the hash itself never leaves the database layer.
	HasPassword bool `json:"hasPassword"`
	// Password and ClearPassword are WRITE-ONLY inputs on create/update: a non-empty Password sets or
	// changes the link's password, ClearPassword removes it; neither is stored on the row as given (only
	// a bcrypt hash is). Validate turns them into passwordHash and clears them, so a response never
	// echoes the password.
	Password      *string `json:"password,omitempty"`
	ClearPassword bool    `json:"clearPassword,omitempty"`
	// passwordHash is the password change to write, computed by Validate: nil = leave as is,
	// "" = remove the password, otherwise the new bcrypt hash.
	passwordHash *string
	// PasswordPageID picks the custom password page (a landing page of the Password-page template in
	// the link's org) shown instead of the built-in password form; null = the built-in form. Omitted on
	// update = unchanged. See docs/LINK_PASSWORD.md, "Custom password page".
	PasswordPageID PageRef `json:"passwordPageId"`
	// PasswordRemember is how long a browser stays unlocked after the right password, in seconds (0 = ask
	// every time); null = the platform default (linkpassword.DefaultRemember). Omitted on update =
	// unchanged.
	PasswordRemember SecondsRef `json:"passwordRememberSeconds"`
	custom           bool
	// failover is what the redirect does while the monitored target is down (docs/LINK_HEALTH.md): nil = the
	// normal redirect, "" = the "temporarily unavailable" page, otherwise the backup URL. Read-only: maintained
	// by the link health checker, read by the redirect's one lookup.
	failover *string
	service.Timestamps
}

func (u *ShortURL) FieldsPtrs() []any {
	return []any{&u.Key, &u.custom, &u.Target, &u.ValidFrom, &u.ValidUntil, &u.CampaignID, &u.OrganizationID, &u.CustomerID, &u.Status, &u.TotalLimit, &u.DailyLimit, &u.HourlyLimit, &u.LandingPageID, &u.RouterID, &u.UTMPassthrough, &u.forwardParams, &u.ConversionTracking, &u.tracksConversions, &u.HasPassword, &u.PasswordPageID.ID, &u.PasswordRemember.Secs, &u.failover, &u.CreatedAt, &u.UpdatedAt}
}

func (u *ShortURL) FieldsVals() []any {
	return []any{u.Key, u.custom, u.Target, u.ValidFrom, u.ValidUntil, u.CampaignID, u.OrganizationID, u.CustomerID, u.Status, u.TotalLimit, u.DailyLimit, u.HourlyLimit, u.LandingPageID, string(u.UTMPassthrough), u.passwordHash, u.PasswordPageID.param(), u.PasswordRemember.param(), string(u.ConversionTracking)}
}

// Failover is what the redirect does instead of going to the target while it is down (docs/LINK_HEALTH.md):
// nil = nothing (the normal redirect), "" = show the "temporarily unavailable" page, otherwise the backup URL.
func (u *ShortURL) Failover() *string { return u.failover }

// SetOwner stamps the server-side owner (active org + creating user) on create,
// overriding any client-supplied values. customer_id is created_by metadata only.
func (u *ShortURL) SetOwner(orgID, customerID *uuid.UUID) {
	u.OrganizationID = orgID
	u.CustomerID = customerID
}

func (u *ShortURL) Owner() (orgID, customerID *uuid.UUID) {
	return u.OrganizationID, u.CustomerID
}

// Destination is where a click resolves: the attached landing page's baked public path when one
// is set, otherwise the free-text target. The landing-page path mirrors landingpage.BakedPath (a
// test guards the two against drift).
func (u *ShortURL) Destination() string {
	if u.LandingPageID != nil {
		return fmt.Sprintf("/landingpages/pages/%s.html", *u.LandingPageID)
	}
	return u.Target
}

// PageDestination is where a click on a landing-page link goes: the page's public baked path, or —
// when the page is private (a password-protected link points at it, this one or another) — the app
// path that serves it after checking the link's unlock (docs/LINK_PASSWORD.md, "Landing pages behind a
// password"). A protected link always goes through the app, even before its page has moved.
func (u *ShortURL) PageDestination(ctx context.Context) string {
	if u.LandingPageID == nil {
		return u.Destination()
	}
	if u.HasPassword {
		return landingpage.ViewPath(u.Key, *u.LandingPageID)
	}
	private, err := landingpage.IsPrivate(ctx, *u.LandingPageID)
	if err != nil {
		slog.Warn("Failed to read a landing page's placement", "page", *u.LandingPageID, "error", err)
	}
	if private {
		return landingpage.ViewPath(u.Key, *u.LandingPageID)
	}
	return u.Destination()
}

// SetsPassword reports whether this create/update sets or changes the link's password (valid after
// Validate). Used to gate the plan's link_passwords switch; removing a password is never gated.
func (u *ShortURL) SetsPassword() bool {
	return u.passwordHash != nil && *u.passwordHash != ""
}

// PasswordChanged reports whether this create/update sets, changes or removes the password (valid
// after Validate).
func (u *ShortURL) PasswordChanged() bool {
	return u.passwordHash != nil
}

// preparePassword turns the write-only inputs into passwordHash (hashing a new password) and clears
// them. An empty password with no clear flag means "no change", so an editor can always send the field.
func (u *ShortURL) preparePassword() error {
	pw := ""
	if u.Password != nil {
		pw = *u.Password
	}
	clear := u.ClearPassword
	u.Password, u.ClearPassword = nil, false
	switch {
	case pw != "" && clear:
		return errors.New("set a password or clear it, not both")
	case clear:
		empty := ""
		u.passwordHash, u.HasPassword = &empty, false
	case pw != "":
		hash, err := linkpassword.Hash(pw)
		if err != nil {
			return err
		}
		u.passwordHash, u.HasPassword = &hash, true
	}
	return nil
}

// IsCustom reports whether the caller supplied an explicit short code (vs. a
// server-generated one). Valid only after Validate() has run (which Parse does).
func (u *ShortURL) IsCustom() bool {
	return u.custom
}

var generator *service.Generator

func init() {
	var err error
	generator, err = service.NewDefaultGenerator()
	if err != nil {
		slog.Error("failed to initialize snowflake generator", "error", err)
		os.Exit(1)
	}
}

func (u *ShortURL) ParseID(idString string) (string, error) {
	return idString, nil
}

func (c *ShortURL) WithID(key string) {
	c.Key = key
}

func (u *ShortURL) Validate() error {
	// TODO: JWT: do not allow custom key, valid_from and valid_until for anonymous users
	// TODO: JWT+: in future implement limitations on custom key, valid_from and valid_until for authenticated users.
	u.custom = u.Key != ""

	// A link needs a destination: a target URL or an attached landing page.
	if u.Target == "" && u.LandingPageID == nil {
		return errors.New("a target URL or landing page is required")
	}
	if err := validateKey(u.Key); err != nil {
		return err
	}
	if err := u.PasswordRemember.validate(); err != nil {
		return err
	}
	if utf8.RuneCountInString(u.Target) > MaxTargetLen {
		return fmt.Errorf("the target URL is longer than %d characters", MaxTargetLen)
	}

	if u.TotalLimit < 0 || u.DailyLimit < 0 || u.HourlyLimit < 0 {
		return errors.New("a click limit can't be negative (0 = no limit)")
	}
	// A zero limit means "unset"; treat it as unlimited. Applied here (rather than
	// only on create) so an update that omits a limit does not zero it out.
	if u.TotalLimit == 0 {
		u.TotalLimit = math.MaxInt32
	}
	if u.DailyLimit == 0 {
		u.DailyLimit = math.MaxInt32
	}
	if u.HourlyLimit == 0 {
		u.HourlyLimit = math.MaxInt32
	}

	// A short URL is valid for a time range [validFrom, validUntil). Both are optional
	// on input: an omitted start means "now", an omitted end means "effectively forever"
	// (matching the DB column default). Defaulted here — like the limits above — so the
	// values are present for entitlement checks and the insert.
	if u.ValidFrom.IsZero() {
		u.ValidFrom = time.Now().UTC()
	}
	if u.ValidUntil.IsZero() {
		u.ValidUntil = defaultValidUntil
	}
	if !u.ValidUntil.After(u.ValidFrom) {
		return errors.New("validUntil must be after validFrom")
	}
	if !u.UTMPassthrough.valid() {
		return fmt.Errorf("utmPassthrough must be %q, %q or %q", PassthroughInherit, PassthroughOn, PassthroughOff)
	}
	if !u.ConversionTracking.valid() {
		return fmt.Errorf("conversionTracking must be %q, %q or %q", PassthroughInherit, PassthroughOn, PassthroughOff)
	}

	return u.preparePassword()
}

// MaxKeyLen and MaxTargetLen mirror the shorturl.key / shorturl.target column sizes, so an over-long
// value is a validation error instead of a failed insert.
const (
	MaxKeyLen    = 32
	MaxTargetLen = 2048
)

// validateKey checks a custom short code ("" = generated): it must fit the column and be usable as
// one path segment of the short link — no whitespace, '/', '?', '#' or '%'.
func validateKey(key string) error {
	if key == "" {
		return nil
	}
	if utf8.RuneCountInString(key) > MaxKeyLen {
		return fmt.Errorf("the short code is longer than %d characters", MaxKeyLen)
	}
	if strings.ContainsFunc(key, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("/?#%", r) }) {
		return errors.New("the short code can't contain spaces or any of / ? # %")
	}
	return nil
}

// defaultValidUntil is the "effectively forever" end of a short URL's validity window
// when the caller does not specify one. It mirrors the valid_until column default.
var defaultValidUntil = time.Date(2050, 1, 1, 0, 0, 0, 0, time.UTC)

func (u *ShortURL) Generate() {
	if !u.custom {
		u.Key = generator.NextBase62ID()
	}

	if u.Status == "" {
		u.Status = utils.StatusActive
	}
}

func (u *ShortURL) MaxAttempts() int {
	if u.custom {
		return 1
	}

	return 10
}

// utmColumns reads utm_passthrough as the API's inherit/on/off plus the EFFECTIVE value (the link's
// override, else its org's default, else off). %s is the shorturl table reference ("shorturl" or an alias).
const utmColumns = `CASE WHEN %[1]s.utm_passthrough IS NULL THEN 'inherit' WHEN %[1]s.utm_passthrough THEN 'on' ELSE 'off' END,
	COALESCE(%[1]s.utm_passthrough, (SELECT o.utm_passthrough FROM organization o WHERE o.id = %[1]s.organization_id), false)`

// convColumns reads conversion_tracking like utmColumns: the API's inherit/on/off plus the EFFECTIVE value
// (the link's override, else its org's default, else off). The org default comes from a subquery on the
// organization's primary key inside the same statement, so the redirect gains no round trip.
const convColumns = `CASE WHEN %[1]s.conversion_tracking IS NULL THEN 'inherit' WHEN %[1]s.conversion_tracking THEN 'on' ELSE 'off' END,
	COALESCE(%[1]s.conversion_tracking, (SELECT o.conversion_tracking FROM organization o WHERE o.id = %[1]s.organization_id), false)`

// utmCreate/utmUpdate map the API value to the column: on/off pin it, inherit clears it. On update, an omitted
// value ("") keeps the current setting, so clients that don't know the field can't reset it.
const (
	utmCreate = "CASE $14::text WHEN 'on' THEN true WHEN 'off' THEN false ELSE NULL END"
	utmUpdate = "CASE $14::text WHEN 'on' THEN true WHEN 'off' THEN false WHEN 'inherit' THEN NULL ELSE utm_passthrough END"
	// convCreate/convUpdate map conversionTracking ($18) the same way.
	convCreate = "CASE $18::text WHEN 'on' THEN true WHEN 'off' THEN false ELSE NULL END"
	convUpdate = "CASE $18::text WHEN 'on' THEN true WHEN 'off' THEN false WHEN 'inherit' THEN NULL ELSE conversion_tracking END"
	// noLimit is a click limit that isn't set (math.MaxInt32, the column default).
	noLimit = "2147483647"
)

// The ($N::uuid IS NULL OR organization_id = $N) clause is the authorization scope;
// RetrieveValidSQL (the public redirect path) is intentionally unscoped.
var (
	// $14 = utm_passthrough (utmCreate), $15 = the password hash ('' / NULL = none), $16 = the password
	// page (PageRef.param: NULL / '' = none), $17 = the unlock duration (SecondsRef.param: NULL / '' =
	// the default), $18 = conversion_tracking (convCreate).
	CreateSQL   = service.CreateSQL[*ShortURL]("INSERT INTO shorturl (key, is_custom, target, valid_from, valid_until, campaign_id, organization_id, customer_id, status, total_limit, daily_limit, hourly_limit, landing_page_id, utm_passthrough, password_hash, password_page_id, password_remember_seconds, conversion_tracking) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, " + utmCreate + ", NULLIF($15::text, ''), NULLIF($16::text, '')::uuid, NULLIF($17::text, '')::int, " + convCreate + ")" + service.ReturningTimestamps)
	RetrieveSQL = service.RetrieveSQL[*ShortURL]("SELECT key, is_custom, target, valid_from, valid_until, campaign_id, organization_id, customer_id, status, total_limit, daily_limit, hourly_limit, landing_page_id, router_id, " + fmt.Sprintf(utmColumns, "shorturl") + ", " + fmt.Sprintf(convColumns, "shorturl") + ", password_hash IS NOT NULL, password_page_id, password_remember_seconds, failover, created_at, updated_at FROM shorturl WHERE key = $1 AND status='active' AND ($2::uuid IS NULL OR organization_id = $2)")
	// The limits come back as what is left: the limit minus the human clicks counted in click_event (bots
	// never use up a limit, so a limit matches what Analytics shows; the lifetime total adds the clicks of
	// dropped months' human clicks, archived_clicks - archived_bot_clicks: see docs/CLICK_EVENTS.md). Days and hours are
	// UTC. A limit that isn't set (noLimit) is not counted, so the common redirect reads no click rows.
	// Counting stops at the limit (LIMIT in the subquery): a used-up limit reads as 0 left, and a click
	// costs at most the limit's rows, never the link's whole history.
	RetrieveValidSQL = service.RetrieveSQL[*ShortURL](`
		SELECT
			u.key, is_custom, target, u.valid_from, u.valid_until, campaign_id, organization_id, customer_id, status,
			u.total_limit - CASE WHEN u.total_limit = ` + noLimit + ` THEN 0
				ELSE u.archived_clicks - u.archived_bot_clicks + (SELECT count(*) FROM (SELECT 1 FROM click_event c
				      WHERE c.key = u.key AND NOT c.bot
				      LIMIT GREATEST(u.total_limit - (u.archived_clicks - u.archived_bot_clicks), 0)) n) END AS total_limit,
			u.daily_limit - CASE WHEN u.daily_limit = ` + noLimit + ` THEN 0
				ELSE (SELECT count(*) FROM (SELECT 1 FROM click_event c WHERE c.key = u.key AND NOT c.bot
				      AND c.ts >= ` + db.DayStartUTC + ` LIMIT GREATEST(u.daily_limit, 0)) n) END AS daily_limit,
			u.hourly_limit - CASE WHEN u.hourly_limit = ` + noLimit + ` THEN 0
				ELSE (SELECT count(*) FROM (SELECT 1 FROM click_event c WHERE c.key = u.key AND NOT c.bot
				      AND c.ts >= ` + db.HourStartUTC + ` LIMIT GREATEST(u.hourly_limit, 0)) n) END AS hourly_limit,
			u.landing_page_id,
			u.router_id,
			` + fmt.Sprintf(utmColumns, "u") + `,
			` + fmt.Sprintf(convColumns, "u") + `,
			u.password_hash IS NOT NULL,
			u.password_page_id,
			u.password_remember_seconds,
			u.failover,
			u.created_at, u.updated_at
		FROM shorturl u
		WHERE u.key = $1 AND u.status='active' AND now() BETWEEN u.valid_from AND u.valid_until`)
	// $14 = utm_passthrough (utmUpdate); $15 = the password change (see passwordHash): NULL keeps the
	// password, '' removes it, otherwise the new hash. Any change bumps password_version, which
	// invalidates outstanding unlock cookies. $16 = the password page (PageRef.param): NULL keeps it, ''
	// clears it, otherwise the page id. $17 = the unlock duration (SecondsRef.param): NULL keeps it, ''
	// resets it to the default, otherwise seconds. $18 = conversion_tracking (convUpdate). $19 = org scope.
	UpdateSQL = service.UpdateSQL[*ShortURL](`UPDATE shorturl SET is_custom = $2, target = $3, valid_from = $4, valid_until = $5, campaign_id = $6, organization_id = $7, customer_id = $8, status = $9, total_limit = $10, daily_limit = $11, hourly_limit = $12, landing_page_id = $13,
		utm_passthrough = ` + utmUpdate + `,
		password_hash = CASE WHEN $15::text IS NULL THEN password_hash ELSE NULLIF($15::text, '') END,
		password_version = password_version + CASE WHEN $15::text IS NULL THEN 0 ELSE 1 END,
		password_page_id = CASE WHEN $16::text IS NULL THEN password_page_id ELSE NULLIF($16::text, '')::uuid END,
		password_remember_seconds = CASE WHEN $17::text IS NULL THEN password_remember_seconds ELSE NULLIF($17::text, '')::int END,
		conversion_tracking = ` + convUpdate + `
		WHERE key = $1 AND ($19::uuid IS NULL OR organization_id = $19)` + service.ReturningTimestamps)
	// $2 = org scope (organization_id); $3 = owner scope (customer_id) — nil for an org admin,
	// so only the creator or an admin can delete.
	DeleteSQL service.DeleteSQL[*ShortURL] = "DELETE FROM shorturl WHERE key = $1 AND ($2::uuid IS NULL OR organization_id = $2) AND ($3::uuid IS NULL OR customer_id = $3)"
	ListSQL                                = service.ListSQL[*ShortURL]("SELECT key, is_custom, target, valid_from, valid_until, campaign_id, organization_id, customer_id, status, total_limit, daily_limit, hourly_limit, landing_page_id, router_id, " + fmt.Sprintf(utmColumns, "shorturl") + ", " + fmt.Sprintf(convColumns, "shorturl") + ", password_hash IS NOT NULL, password_page_id, password_remember_seconds, failover, created_at, updated_at FROM shorturl WHERE status='active' AND ($1::uuid IS NULL OR organization_id = $1) OFFSET $2 LIMIT $3")
)

// CountForOrg returns the number of active short URLs owned by an organization.
func CountForOrg(ctx context.Context, orgID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM shorturl WHERE organization_id = $1 AND status = 'active'", orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count short URLs for organization %v: %w", orgID, err)
	}
	return n, nil
}

// CountForCampaign returns the number of active short URLs in a campaign — used to enforce
// the plan's per-campaign quota.
func CountForCampaign(ctx context.Context, campaignID uuid.UUID) (int, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM shorturl WHERE campaign_id = $1 AND status = 'active'", campaignID).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count short URLs for campaign %v: %w", campaignID, err)
	}
	return n, nil
}

// ValidateLandingPage ensures the referenced landing page exists and (when the caller is
// org-scoped) belongs to that org, so a short URL can only be wired to a page the caller owns.
// orgScope nil (superadmin / anonymous) checks existence only.
func ValidateLandingPage(ctx context.Context, pageID uuid.UUID, orgScope *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var template string
	const q = "SELECT template FROM landingpage WHERE id = $1 AND status != 'deleted' AND ($2::uuid IS NULL OR organization_id = $2)"
	err = conn.QueryRow(ctx, q, pageID, orgScope).Scan(&template)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: landing page %v", service.ErrNotFound, pageID)
	}
	if err != nil {
		return fmt.Errorf("failed to verify landing page %v: %w", pageID, err)
	}
	// A password page is shown by the password gate at the link's own address; as a link's landing page
	// it would be a static form that can't unlock anything.
	if template == passwordTemplate {
		return fmt.Errorf("%w: a password page can't be a link's landing page; choose it as the link's password page", service.ErrValidation)
	}
	return nil
}

// ValidateKeysInOrg ensures every provided short-URL key exists and (when org-scoped) belongs to
// that org — used to confirm a router's branch targets are the caller's own links.
func ValidateKeysInOrg(ctx context.Context, keys []string, orgScope *uuid.UUID) error {
	if len(keys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		seen[k] = struct{}{}
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var n int
	if err := conn.QueryRow(ctx,
		"SELECT count(DISTINCT key) FROM shorturl WHERE key = ANY($1) AND status != 'deleted' AND ($2::uuid IS NULL OR organization_id = $2)",
		keys, orgScope).Scan(&n); err != nil {
		return fmt.Errorf("failed to verify target links: %w", err)
	}
	if n != len(seen) {
		return fmt.Errorf("%w: one or more target links are not in this organization", service.ErrNotFound)
	}
	return nil
}

// OnwardTarget returns where an interstitial landing page's CTA should continue to: the entry
// link's own (already-screened) target. The second return is false for an unknown key (→ 404);
// true with an empty target means "no onward step" (no page attached, or the page itself is the
// destination), so the page simply hides its CTA. Public — the redirect already reveals the target.
//
// query is the page's own query string: when the link forwards UTM parameters (docs/UTM.md), the
// redirect carried them onto the page URL (?s=<key>&utm_source=…), and they are merged into the
// onward target here exactly as the redirect would merge them into a plain target.
func OnwardTarget(ctx context.Context, key string, query url.Values) (target string, found bool, err error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return "", false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	var pageID *uuid.UUID
	var forward bool
	switch err := conn.QueryRow(ctx, "SELECT target, landing_page_id, COALESCE(utm_passthrough, (SELECT o.utm_passthrough FROM organization o WHERE o.id = shorturl.organization_id), false) FROM shorturl WHERE key = $1 AND status = 'active'", key).Scan(&target, &pageID, &forward); {
	case errors.Is(err, pgx.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("failed to read short URL %q: %w", key, err)
	}
	// No page, or a terminal page link (target is the page's own baked path) → nothing onward.
	if pageID == nil || target == (&ShortURL{LandingPageID: pageID}).Destination() {
		return "", true, nil
	}
	if forward {
		// qr= was already translated by the redirect (and isn't forwarded), so only utm_* matter here.
		utmOnly := url.Values{}
		for k, v := range query {
			if k != utm.QRParam {
				utmOnly[k] = v
			}
		}
		target = utm.Merge(target, utm.Params(utmOnly, nil))
	}
	return target, true, nil
}

// KeysForLandingPage returns the keys of active short URLs pointing at a landing page, org-scoped
// (nil scope = all, for a superadmin). Used to refresh their cached previews when the page's content
// changes, since the preview is cached per short-link key.
func KeysForLandingPage(ctx context.Context, pageID uuid.UUID, orgScope *uuid.UUID) ([]string, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	rows, err := conn.Query(ctx,
		"SELECT key FROM shorturl WHERE landing_page_id = $1 AND status = 'active' AND ($2::uuid IS NULL OR organization_id = $2)",
		pageID, orgScope)
	if err != nil {
		return nil, fmt.Errorf("failed to list short URLs for page %s: %w", pageID, err)
	}
	defer rows.Close()

	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// SetLandingPage attaches (pageID non-nil) or detaches (pageID nil) a landing page on an existing
// short URL, touching only that column so the link's target/limits/schedule are preserved. The
// caller must have verified owner-or-admin access and, when attaching, the page's org (see
// ValidateLandingPage). Detaching leaves the original target as the redirect fallback.
func SetLandingPage(ctx context.Context, key string, pageID *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, "UPDATE shorturl SET landing_page_id = $2, updated_at = now() WHERE key = $1 AND status = 'active'", key, pageID)
	if err != nil {
		return fmt.Errorf("failed to set landing page for %q: %w", key, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: short URL %s", service.ErrNotFound, key)
	}
	return nil
}

// SetRouter attaches (routerID non-nil) or detaches (nil) the router a link resolves through,
// touching only that column. The caller must have verified owner-or-admin access and the router's
// org. A router takes precedence over an attached page / plain target at redirect time.
func SetRouter(ctx context.Context, key string, routerID *uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()

	tag, err := conn.Exec(ctx, "UPDATE shorturl SET router_id = $2, updated_at = now() WHERE key = $1 AND status = 'active'", key, routerID)
	if err != nil {
		return fmt.Errorf("failed to set router for %q: %w", key, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: short URL %s", service.ErrNotFound, key)
	}
	return nil
}

// LoadActive returns an active short URL by key, unscoped — used to follow a router chain to its
// next hop (branch targets are short URLs).
func LoadActive(ctx context.Context, key string) (*ShortURL, error) {
	return service.Retrieve(ctx, RetrieveSQL, key, nil, func(u *ShortURL) (*ShortURL, error) { return u, nil })
}

// QuotaError is a create refused because the owning organization is at a plan quota (its total
// short-URL count, or a campaign's). It unwraps to service.ErrForbidden — so the HTTP status and the
// message are unchanged — while letting a bulk import tell "plan limit reached" from other refusals
// and stop early once the org-wide quota is hit (OrgWide).
type QuotaError struct {
	OrgWide bool
	msg     string
}

func (e *QuotaError) Error() string { return service.ErrForbidden.Error() + ": " + e.msg }
func (e *QuotaError) Unwrap() error { return service.ErrForbidden }

// usage supplies what the create path checks against: the org's effective entitlements and its
// current link counts. A single create reads them from the DB each time (dbUsage); a bulk import
// reads them once and adds the links it accepted so far, so a dry run projects the quota correctly.
type usage interface {
	entitlements(ctx context.Context, orgID uuid.UUID) (entitlement.Entitlements, error)
	orgCount(ctx context.Context, orgID uuid.UUID) (int, error)
	campaignCount(ctx context.Context, campaignID uuid.UUID) (int, error)
}

type dbUsage struct{}

func (dbUsage) entitlements(ctx context.Context, orgID uuid.UUID) (entitlement.Entitlements, error) {
	// The org's EFFECTIVE entitlements (plan default + any superadmin override), not just the raw
	// plan tier, so a comped org is enforced against what it was actually granted.
	return entitlement.ForOrg(ctx, orgID)
}
func (dbUsage) orgCount(ctx context.Context, orgID uuid.UUID) (int, error) {
	return CountForOrg(ctx, orgID)
}
func (dbUsage) campaignCount(ctx context.Context, campaignID uuid.UUID) (int, error) {
	return CountForCampaign(ctx, campaignID)
}

// enforceEntitlements rejects a create that the owning organization's plan does not
// allow: a custom short code on a plan without it, or exceeding the plan's short-URL
// quota. Entitlements attach to organizations; ownerless ("quick shorten") links have no
// plan to enforce and are left untouched.
func enforceEntitlements(ctx context.Context, url *ShortURL, orgID *uuid.UUID, use usage) error {
	if orgID == nil {
		if url.SetsPassword() {
			// A guest link has no owner who could ever change or remove its password.
			return errNoOrgPassword
		}
		return nil
	}
	ent, err := use.entitlements(ctx, *orgID)
	if err != nil {
		return err
	}

	if url.SetsPassword() {
		if err := passwordAllowed(ent); err != nil {
			return err
		}
	}
	if url.ConversionTracking == PassthroughOn && ent.ConversionsMonthly == 0 {
		return ErrConversionsNotInPlan(ent.Plan)
	}
	if url.IsCustom() && !ent.CustomKeys {
		return fmt.Errorf("%w: a custom short code is not available on plan %d", service.ErrForbidden, ent.Plan)
	}
	if !entitlement.Unlimited(ent.MaxShortURLs) {
		n, err := use.orgCount(ctx, *orgID)
		if err != nil {
			return err
		}
		if n >= ent.MaxShortURLs {
			return &QuotaError{OrgWide: true, msg: fmt.Sprintf("short-URL quota of %d reached for plan %d", ent.MaxShortURLs, ent.Plan)}
		}
	}
	if url.CampaignID != nil && !entitlement.Unlimited(ent.MaxURLsPerCampaign) {
		n, err := use.campaignCount(ctx, *url.CampaignID)
		if err != nil {
			return err
		}
		if n >= ent.MaxURLsPerCampaign {
			return &QuotaError{msg: fmt.Sprintf("per-campaign quota of %d reached for plan %d", ent.MaxURLsPerCampaign, ent.Plan)}
		}
	}
	// Cap the link lifetime to the plan's maximum. We CLAMP rather than reject: the default
	// validity is "forever", so rejecting would fail every create that doesn't set an expiry.
	// Clamping hands the caller the longest window their plan allows.
	if ent.MaxTTLSeconds > 0 {
		maxUntil := url.ValidFrom.Add(time.Duration(ent.MaxTTLSeconds) * time.Second)
		if url.ValidUntil.After(maxUntil) {
			url.ValidUntil = maxUntil
		}
	}
	return nil
}

// createEnv parameterizes the shared create path for its two callers: a single create (POST
// /shorturls) and a bulk import. Both run the SAME rules (prepareCreate); only where usage counts
// come from and how a flagged target is penalized differ.
type createEnv struct {
	use      usage
	moderate func(ctx context.Context, orgID, userID *uuid.UUID, reason string)
}

var singleCreate = createEnv{use: dbUsage{}, moderate: autoModerate}

func CreateShortURL(ctx context.Context, requestBody []byte, orgID, userID *uuid.UUID) (*ShortURL, error) {
	url, err := service.Parse[*ShortURL](ctx, requestBody)
	if err != nil {
		return nil, err
	}
	if err := prepareCreate(ctx, url, orgID, userID, singleCreate); err != nil {
		return nil, err
	}
	return insert(ctx, url)
}

// prepareCreate applies every business rule of creating a (validated) short URL, without writing it:
// URL-risk screening, reserved-code screening, ownership stamping, landing-page ownership and the
// plan's entitlements (custom codes, quotas, TTL clamp). It may adjust url (owner, derived target,
// clamped validUntil). Shared by the single create and the bulk import (dry run and real).
func prepareCreate(ctx context.Context, url *ShortURL, orgID, userID *uuid.UUID, env createEnv) error {
	// Refuse phishing/malware targets up front — a known-bad link must never live under our
	// domain (it would get the whole domain blocklisted). A link pointing at one of our own
	// landing pages has no external target to screen (its stored target is derived below).
	if url.LandingPageID == nil {
		if err := screenTargetWith(ctx, url.Target, orgID, userID, env.moderate); err != nil {
			return err
		}
	}

	// Block custom codes reserved by a brand (unless this org is the owner).
	if url.IsCustom() {
		if err := screenCustomKey(ctx, url.Key, orgID); err != nil {
			return err
		}
	}

	url.SetOwner(orgID, userID)
	if url.UTMPassthrough == "" {
		url.UTMPassthrough = PassthroughInherit // new links follow the org default
	}
	if url.ConversionTracking == "" {
		url.ConversionTracking = PassthroughInherit
	}

	// A short URL may point at one of the org's landing pages; verify ownership so a link can't
	// be wired to another org's (or a non-existent) page — which would also trip the FK on insert.
	if url.LandingPageID != nil {
		if err := ValidateLandingPage(ctx, *url.LandingPageID, orgID); err != nil {
			return err
		}
		// The destination is the page; store its path as the target so the row has a sensible value
		// (and a fallback if the page is later detached). Destination() ignores target while a page
		// is attached, so the live redirect still resolves the page.
		if url.Target == "" {
			url.Target = url.Destination()
		}
	}

	// A custom password page must be one of the org's own password pages.
	if id := url.PasswordPageID.ID; id != nil {
		if err := ValidatePasswordPage(ctx, *id, orgID); err != nil {
			return err
		}
	}

	return enforceEntitlements(ctx, url, orgID, env.use)
}

// insert writes a prepared short URL. A custom key that already exists fails with service.ErrConflict.
func insert(ctx context.Context, url *ShortURL) (*ShortURL, error) {
	return service.CreateRecord(ctx, CreateSQL, url, 0)
}

// limitMessages are the visitor-facing texts of a refused click (429), in the languages the web app ships.
// Like the password page (linkpassword), they pick a language from Accept-Language (visitorlang.Pick) until server-side i18n
// (docs/I18N.md, phase I8) lands.
var limitMessages = map[string]map[string]string{
	"en": {
		LimitTotal: "Total limit of this URL is exceeded",
		LimitDay:   "Daily limit of this URL is exceeded. Try again tomorrow",
		LimitHour:  "Hourly limit of this URL is exceeded. Try again at the beginning of the next hour",
	},
	"ru": {
		LimitTotal: "Лимит переходов по этой ссылке исчерпан",
		LimitDay:   "Дневной лимит переходов по этой ссылке исчерпан. Попробуйте завтра",
		LimitHour:  "Часовой лимит переходов по этой ссылке исчерпан. Попробуйте в начале следующего часа",
	},
	"he": {
		LimitTotal: "מכסת הכניסות לקישור זה נוצלה",
		LimitDay:   "המכסה היומית של קישור זה נוצלה. נסו שוב מחר",
		LimitHour:  "המכסה השעתית של קישור זה נוצלה. נסו שוב בתחילת השעה הבאה",
	},
}

// Limit periods, as LimitsUsedUp reports them and limitMessages keys them.
const (
	LimitTotal = "total"
	LimitDay   = "day"
	LimitHour  = "hour"
)

// GetLimitExceededMessage says why the redirect refuses a click whose link (as RetrieveValidSQL reads it:
// limits are what is left) has a limit used up, in the visitor's language (an Accept-Language header),
// and the seconds until it may succeed (-1: never, the lifetime total). "" = not refused. The longest wait
// wins: total, then day, then hour. Days and hours are UTC, as the limits count them.
func GetLimitExceededMessage(url *ShortURL, acceptLanguage string) (string, int) {
	period, reset := LimitExceeded(url, time.Now())
	if period == "" {
		return "", 0
	}
	msg := limitMessages[visitorlang.Pick(acceptLanguage)][period]
	if reset.IsZero() {
		return msg, -1
	}
	return msg, seconds(reset)
}

// LimitExceeded is the limit (LimitTotal, LimitDay, LimitHour; "" = none) that refuses a click on url
// (as RetrieveValidSQL reads it) at now, and the UTC instant it resets (zero for the lifetime total,
// which never does). The longest wait wins: total, then day, then hour.
func LimitExceeded(url *ShortURL, now time.Time) (string, time.Time) {
	t := now.UTC()
	switch {
	case url.TotalLimit <= 0:
		return LimitTotal, time.Time{}
	case url.DailyLimit <= 0:
		return LimitDay, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
	case url.HourlyLimit <= 0:
		return LimitHour, t.Truncate(time.Hour).Add(time.Hour)
	}
	return "", time.Time{}
}

// State is what LookupState reads of a link the redirect couldn't resolve.
type State struct {
	Status     utils.Status
	ValidFrom  time.Time
	ValidUntil time.Time
	Now        time.Time // the database clock, the one RetrieveValidSQL compares the validity window with
}

// LookupState reads the status and validity window of a link by key, whatever they are, so the redirect
// can tell a visitor why the link didn't resolve (expired, not active yet, disabled). service.ErrNotFound
// when there is no such link. Only the redirect's failure path calls it: a working redirect never pays it.
func LookupState(ctx context.Context, key string) (*State, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	var st State
	err = conn.QueryRow(ctx, "SELECT status, valid_from, valid_until, now() FROM shorturl WHERE key = $1", key).
		Scan(&st.Status, &st.ValidFrom, &st.ValidUntil, &st.Now)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, service.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read short URL state: %w", err)
	}
	return &st, nil
}

// LimitsUsedUp lists the click limits ("total", "day", "hour") that the click being redirected uses up:
// the link, as read by the redirect (limits are what is left), has exactly one click left in them. It
// is how link.limit_reached is published once per period instead of on every refused click. Only a human
// click uses a limit up: stats skips the report for a bot (bots don't count against limits).
func LimitsUsedUp(url *ShortURL) []string {
	var out []string
	if url.TotalLimit == 1 {
		out = append(out, LimitTotal)
	}
	if url.DailyLimit == 1 {
		out = append(out, LimitDay)
	}
	if url.HourlyLimit == 1 {
		out = append(out, LimitHour)
	}
	return out
}

func seconds(t time.Time) int {
	return int(time.Until(t).Seconds())
}

// ClaimOwnerless assigns guest-created ("quick shorten") short URLs to orgID/customerID. Only rows
// still ownerless are claimed, so a link can't be hijacked once it belongs to someone. Returns how
// many were claimed. The keys preserve their existing click stats.
func ClaimOwnerless(ctx context.Context, keys []string, orgID, customerID uuid.UUID) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx,
		"UPDATE shorturl SET organization_id = $1, customer_id = $2 WHERE key = ANY($3) AND organization_id IS NULL AND customer_id IS NULL",
		orgID, customerID, keys)
	if err != nil {
		return 0, fmt.Errorf("failed to claim short URLs: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// MoveToCampaign reassigns the given links to campaignID (nil = remove from any campaign), scoped to
// the org and to owner-or-admin (ownerScope nil = admin may move any). Returns how many were moved.
func MoveToCampaign(ctx context.Context, keys []string, campaignID, orgScope, ownerScope *uuid.UUID) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tag, err := conn.Exec(ctx,
		"UPDATE shorturl SET campaign_id = $1 WHERE key = ANY($2) AND status = 'active' AND ($3::uuid IS NULL OR organization_id = $3) AND ($4::uuid IS NULL OR customer_id = $4)",
		campaignID, keys, orgScope, ownerScope)
	if err != nil {
		return 0, fmt.Errorf("failed to move short URLs to campaign: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
