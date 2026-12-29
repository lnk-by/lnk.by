// Package referral is the Referral bonus (docs/REFERRALS.md): a user invites someone to lnk.by (an emailed
// platform invite or a personal referral link); when the invitee pays, after a hold, the referrer's bonus
// organization gets extra capacity computed from what the invitee pays, as additive entitlement grants. The
// bonus follows the invitee's payment (recomputed at every renewal and plan change), is paused when they
// stop paying and ends after the resume window.
package referral

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/audit"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/sealedcontext"
)

// Referral statuses (docs/REFERRALS.md, "Referral statuses").
const (
	StatusInvited     = "invited"
	StatusSignedUp    = "signed_up"
	StatusOnHold      = "on_hold"
	StatusActive      = "active"
	StatusWaiting     = "waiting"
	StatusSuspended   = "suspended"
	StatusEnded       = "ended"
	StatusNotEligible = "not_eligible"
	StatusRevoked     = "revoked"
	StatusExpired     = "expired"
	StatusCanceled    = "canceled"
)

// Reasons (referral.reason).
const (
	ReasonSelf            = "self"
	ReasonExistingAccount = "existing_account"
	ReasonColleague       = "colleague"
	ReasonDisposable      = "disposable"
	ReasonNoBonusOrg      = "no_bonus_org"
	ReasonBelowMinimum    = "below_minimum" // signed_up: paid, but less than referral.min_payment
	ReasonCurrency        = "currency"      // signed_up: paid in a currency without rates / minimum
	ReasonReview          = "review"        // on_hold: over referral.max_per_month, waits for a superadmin
	ReasonStoppedPaying   = "stopped_paying"
	ReasonRefunded        = "refunded"
	ReasonInviteeBlocked  = "invitee_blocked"
	ReasonSuperadmin      = "superadmin"
	ReasonOrgDeleted      = "org_deleted"
	ReasonOtherReferral   = "other_referral" // joined through another invitation
	ReasonWithdrawn       = "withdrawn"
)

// KindPlatformInvite is the sealed-context kind of an emailed invitation to lnk.by.
const KindPlatformInvite = "platform_invite"

// claimWindow: only accounts created this recently may be claimed as referrals ("new to lnk.by").
const claimWindow = 72 * time.Hour

// systemActor attributes lifecycle changes to the referral component.
var systemActor = &audit.Actor{Kind: audit.ActorSystem, System: "referral"}

// ErrDisabled: the program is switched off (referral.enabled).
var ErrDisabled = fmt.Errorf("%w: the Referral bonus is not available", service.ErrForbidden)

// ErrTooManyInvites: the daily invitation limit is reached.
var ErrTooManyInvites = errors.New("too many invitations today")

// Referral is one invitation-to-payment record, as the referrer (or a superadmin) sees it.
type Referral struct {
	ID            uuid.UUID      `json:"id"`
	ReferrerID    *uuid.UUID     `json:"referrerId"`
	ReferrerEmail string         `json:"referrerEmail,omitempty"` // superadmin view only
	BonusOrgID    *uuid.UUID     `json:"bonusOrgId"`
	BonusOrgName  string         `json:"bonusOrgName,omitempty"`
	Source        string         `json:"source"`
	Invitee       string         `json:"invitee"` // as typed (invite) or masked (link)
	InviteeID     *uuid.UUID     `json:"inviteeId,omitempty"`
	Status        string         `json:"status"`
	Reason        *string        `json:"reason"`
	PayingOrgID   *uuid.UUID     `json:"payingOrgId,omitempty"` // superadmin view only
	Currency      *string        `json:"currency"`
	CountedMinor  *int64         `json:"countedMinor"`
	Bonus         map[string]int `json:"bonus"` // active (or suspended) grant deltas by entitlement JSON name
	CreatedAt     time.Time      `json:"createdAt"`
	SignedUpAt    *time.Time     `json:"signedUpAt"`
	QualifiedAt   *time.Time     `json:"qualifiedAt"`
	HoldUntil     *time.Time     `json:"holdUntil"`
	ActivatedAt   *time.Time     `json:"activatedAt"`
	SuspendedAt   *time.Time     `json:"suspendedAt"`
	EndedAt       *time.Time     `json:"endedAt"`
	inviteeEmail  string
}

const referralCols = `r.id, r.referrer_id, r.bonus_org_id, COALESCE(o.name, ''), r.source, COALESCE(r.invitee_email, ''), r.invitee_id,
	r.status, r.reason, r.paying_org_id, r.currency, r.counted_minor, r.created_at, r.signed_up_at, r.qualified_at, r.hold_until,
	r.activated_at, r.suspended_at, r.ended_at, COALESCE(c.email, '')`

const referralFrom = ` FROM referral r LEFT JOIN organization o ON o.id = r.bonus_org_id LEFT JOIN customer c ON c.id = r.referrer_id`

func scanReferral(row pgx.Row) (*Referral, error) {
	r := &Referral{}
	err := row.Scan(&r.ID, &r.ReferrerID, &r.BonusOrgID, &r.BonusOrgName, &r.Source, &r.inviteeEmail, &r.InviteeID,
		&r.Status, &r.Reason, &r.PayingOrgID, &r.Currency, &r.CountedMinor, &r.CreatedAt, &r.SignedUpAt, &r.QualifiedAt, &r.HoldUntil,
		&r.ActivatedAt, &r.SuspendedAt, &r.EndedAt, &r.ReferrerEmail)
	if err != nil {
		return nil, err
	}
	r.Invitee = r.inviteeEmail
	if r.Source == "link" {
		r.Invitee = maskEmail(r.inviteeEmail)
	}
	r.Bonus = map[string]int{}
	return r, nil
}

// execQuerier is satisfied by *pgxpool.Conn and pgx.Tx.
type execQuerier interface {
	querier
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func loadReferral(ctx context.Context, q querier, id uuid.UUID, lock bool) (*Referral, error) {
	sql := "SELECT " + referralCols + referralFrom + " WHERE r.id = $1"
	if lock {
		sql += " FOR UPDATE OF r"
	}
	r, err := scanReferral(q.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: referral %v", service.ErrNotFound, id)
	}
	return r, err
}

// attachBonus fills each referral's Bonus from its active or suspended grants.
func attachBonus(ctx context.Context, q querier, list []*Referral) error {
	if len(list) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(list))
	byID := map[uuid.UUID]*Referral{}
	for i, r := range list {
		ids[i] = r.ID
		byID[r.ID] = r
	}
	rows, err := q.Query(ctx, `SELECT source_id, feature, delta FROM entitlement_grant
		WHERE source_kind = 'referral' AND source_id = ANY($1) AND status IN ('active', 'suspended') AND delta IS NOT NULL`, ids)
	if err != nil {
		return fmt.Errorf("failed to read referral grants: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var f string
		var d int
		if err := rows.Scan(&id, &f, &d); err != nil {
			return err
		}
		if gf, ok := entitlement.GrantFeatureByColumn(f); ok {
			byID[id].Bonus[gf.JSON] = d
		}
	}
	return rows.Err()
}

func record(ctx context.Context, q execQuerier, r *Referral, action string, actor *audit.Actor, changes map[string]any) error {
	e := audit.Entry{Action: action, OrgID: r.BonusOrgID, ObjectType: "referral", ObjectID: r.ID.String(), Actor: actor,
		Changes: audit.Fields(changes)}
	return audit.Record(ctx, q, e)
}

// setStatus moves a referral to status with reason (nil clears it) and queues a notice to the referrer.
func setStatus(ctx context.Context, q execQuerier, r *Referral, status string, reason *string, notice string, extra string, args ...any) error {
	sql := "UPDATE referral SET status = $2, reason = $3, pending_notice = COALESCE(NULLIF($4, ''), pending_notice), updated_at = now()"
	if extra != "" {
		sql += ", " + extra
	}
	all := append([]any{r.ID, status, reason, notice}, args...)
	if _, err := q.Exec(ctx, sql+" WHERE id = $1", all...); err != nil {
		return fmt.Errorf("failed to update referral %v: %w", r.ID, err)
	}
	r.Status, r.Reason = status, reason
	return nil
}

func strp(s string) *string { return &s }

// --- invitations -----------------------------------------------------------------------------------------

// isOrgAdmin reports whether customer admins an active organization.
func isOrgAdmin(ctx context.Context, q querier, org, customer uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM membership m JOIN organization o ON o.id = m.organization_id
		WHERE m.organization_id = $1 AND m.customer_id = $2 AND m.role = 'admin' AND o.status = 'active')`, org, customer).Scan(&ok)
	return ok, err
}

// Invite sends a platform invitation: an email-bound, single-use sealed context ("join lnk.by") plus a
// referral in status invited. The referrer must admin bonusOrg (the transport checks it as well). Returns
// the referral and the token for the email link.
func Invite(ctx context.Context, referrer uuid.UUID, bonusOrg uuid.UUID, email string, now time.Time) (*Referral, string, error) {
	s := GetSettings(ctx)
	if !s.Enabled {
		return nil, "", ErrDisabled
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil || !strings.Contains(addr.Address, "@") {
		return nil, "", fmt.Errorf("%w: %q is not an email address", service.ErrValidation, email)
	}
	email = addr.Address
	norm := NormalizeEmail(email)

	conn, err := db.Get(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	if ok, err := isOrgAdmin(ctx, conn, bonusOrg, referrer); err != nil {
		return nil, "", err
	} else if !ok {
		return nil, "", fmt.Errorf("%w: only an admin of the organization may earn a bonus for it", service.ErrForbidden)
	}
	var mine string
	if err := conn.QueryRow(ctx, "SELECT COALESCE(email_norm, '') FROM customer WHERE id = $1", referrer).Scan(&mine); err != nil {
		return nil, "", fmt.Errorf("failed to read the referrer: %w", err)
	}
	if mine == norm {
		return nil, "", fmt.Errorf("%w: that's your own address", service.ErrValidation)
	}
	var today, recent int
	if err := conn.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE referrer_id = $1 AND source = 'invite' AND created_at > $3::timestamptz - interval '1 day'),
			count(*) FILTER (WHERE invitee_email_norm = $2 AND source = 'invite' AND created_at > $3::timestamptz - interval '30 days' AND status = 'invited')
		FROM referral WHERE referrer_id = $1 OR invitee_email_norm = $2`, referrer, norm, now).Scan(&today, &recent); err != nil {
		return nil, "", fmt.Errorf("failed to check invitation limits: %w", err)
	}
	if today >= s.InvitesPerDay {
		return nil, "", ErrTooManyInvites
	}
	if recent > 0 {
		return nil, "", fmt.Errorf("%w: this address was invited to lnk.by recently", service.ErrConflict)
	}

	id, err := uuid.NewV4()
	if err != nil {
		return nil, "", err
	}
	payload := map[string]any{"referral_id": id.String(), "referrer_id": referrer.String(), "bonus_org_id": bonusOrg.String()}
	token, err := sealedcontext.Mint(ctx, KindPlatformInvite, payload, &email, &bonusOrg, &referrer, s.InviteTTL, 1)
	if err != nil {
		return nil, "", err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `INSERT INTO referral (id, referrer_id, bonus_org_id, source, token, invitee_email, invitee_email_norm, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'invite', $4, $5, $6, 'invited', $7, $7)`, id, referrer, bonusOrg, token, email, norm, now); err != nil {
		return nil, "", fmt.Errorf("failed to record the invitation: %w", err)
	}
	r, err := loadReferral(ctx, tx, id, false)
	if err != nil {
		return nil, "", err
	}
	if err := record(ctx, tx, r, "referral.invited", nil, map[string]any{"email": email}); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", err
	}
	return r, token, nil
}

// InviteInfo is what an invitee sees on the invitation page.
type InviteInfo struct {
	Referrer string `json:"referrer"` // the referrer's name
	Email    string `json:"email"`
	Expired  bool   `json:"expired"`
}

// DescribeInvite returns display info for a platform invitation (does not consume it).
func DescribeInvite(ctx context.Context, token string) (*InviteInfo, error) {
	sc, err := sealedcontext.Get(ctx, token)
	if err != nil {
		return nil, err
	}
	if sc.Kind != KindPlatformInvite {
		return nil, sealedcontext.ErrNotFound
	}
	info := &InviteInfo{Expired: sc.Expired()}
	if sc.Email != nil {
		info.Email = *sc.Email
	}
	if sc.CreatedBy != nil {
		conn, err := db.Get(ctx)
		if err == nil {
			_ = conn.QueryRow(ctx, "SELECT name FROM customer WHERE id = $1", *sc.CreatedBy).Scan(&info.Referrer)
			conn.Release()
		}
	}
	return info, nil
}

// Withdraw cancels the referrer's own invitation that nobody accepted yet.
func Withdraw(ctx context.Context, referrer, id uuid.UUID) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	r, err := loadReferral(ctx, tx, id, true)
	if err != nil {
		return err
	}
	if r.ReferrerID == nil || *r.ReferrerID != referrer {
		return fmt.Errorf("%w: referral %v", service.ErrNotFound, id)
	}
	if r.Status != StatusInvited {
		return fmt.Errorf("%w: only an invitation nobody accepted yet can be withdrawn", service.ErrConflict)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM sealed_context WHERE token = (SELECT token FROM referral WHERE id = $1)", id); err != nil {
		return err
	}
	if err := setStatus(ctx, tx, r, StatusCanceled, strp(ReasonWithdrawn), "", "ended_at = now()"); err != nil {
		return err
	}
	if err := record(ctx, tx, r, "referral.withdrawn", nil, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// --- referral links --------------------------------------------------------------------------------------

// Link is a user's personal referral code.
type Link struct {
	Code       string     `json:"code"`
	BonusOrgID *uuid.UUID `json:"bonusOrgId"`
	ShortKey   *string    `json:"shortKey"`
}

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // no 0/O, 1/I

func newCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(b)
}

// GetLink returns the user's referral link, minting it on first use with defaultOrg as the bonus
// organization when the user admins it (else the first organization they admin, else none).
func GetLink(ctx context.Context, customer uuid.UUID, defaultOrg *uuid.UUID) (*Link, bool, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	l := &Link{}
	err = conn.QueryRow(ctx, "SELECT code, bonus_org_id, short_key FROM referral_link WHERE customer_id = $1", customer).Scan(&l.Code, &l.BonusOrgID, &l.ShortKey)
	if err == nil {
		return l, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, false, err
	}
	var org *uuid.UUID
	if defaultOrg != nil {
		if ok, err := isOrgAdmin(ctx, conn, *defaultOrg, customer); err != nil {
			return nil, false, err
		} else if ok {
			org = defaultOrg
		}
	}
	if org == nil {
		var first uuid.UUID
		if err := conn.QueryRow(ctx, `SELECT m.organization_id FROM membership m JOIN organization o ON o.id = m.organization_id
			WHERE m.customer_id = $1 AND m.role = 'admin' AND o.status = 'active' ORDER BY o.created_at LIMIT 1`, customer).Scan(&first); err == nil {
			org = &first
		}
	}
	for range 5 {
		l.Code, l.BonusOrgID = newCode(), org
		tag, err := conn.Exec(ctx, "INSERT INTO referral_link (customer_id, code, bonus_org_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", customer, l.Code, org)
		if err != nil {
			return nil, false, fmt.Errorf("failed to create the referral link: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return l, true, nil
		}
		// a code collision, or a concurrent first call: read again
		if err := conn.QueryRow(ctx, "SELECT code, bonus_org_id, short_key FROM referral_link WHERE customer_id = $1", customer).Scan(&l.Code, &l.BonusOrgID, &l.ShortKey); err == nil {
			return l, false, nil
		}
	}
	return nil, false, fmt.Errorf("failed to create a unique referral code")
}

// SetLinkShortKey remembers the lnk.by short link made for the referral link.
func SetLinkShortKey(ctx context.Context, customer uuid.UUID, key *string) error {
	conn, err := db.Get(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	_, err = conn.Exec(ctx, "UPDATE referral_link SET short_key = $2, updated_at = now() WHERE customer_id = $1", customer, key)
	return err
}

// SetLinkOrg changes the bonus organization of the user's referral link (they must admin it).
func SetLinkOrg(ctx context.Context, customer, org uuid.UUID) (*Link, error) {
	if _, _, err := GetLink(ctx, customer, nil); err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if ok, err := isOrgAdmin(ctx, conn, org, customer); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("%w: only an admin of the organization may earn a bonus for it", service.ErrForbidden)
	}
	if _, err := conn.Exec(ctx, "UPDATE referral_link SET bonus_org_id = $2, updated_at = now() WHERE customer_id = $1", customer, org); err != nil {
		return nil, err
	}
	l, _, err := GetLink(ctx, customer, nil)
	return l, err
}

// RotateLink replaces the user's referral code (the old one stops working). The short link, if any, is
// returned so the caller can retarget or drop it.
func RotateLink(ctx context.Context, customer uuid.UUID) (*Link, error) {
	if _, _, err := GetLink(ctx, customer, nil); err != nil {
		return nil, err
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	for range 5 {
		tag, err := conn.Exec(ctx, "UPDATE referral_link SET code = $2, updated_at = now() WHERE customer_id = $1 AND NOT EXISTS (SELECT 1 FROM referral_link WHERE code = $2)", customer, newCode())
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 1 {
			audit.Log(ctx, audit.Entry{Action: "referral.link_rotated", ObjectType: "customer", ObjectID: customer.String()})
			l, _, err := GetLink(ctx, customer, nil)
			return l, err
		}
	}
	return nil, fmt.Errorf("failed to create a unique referral code")
}

// --- claiming (the invitee signed up) ----------------------------------------------------------------------

// Claim links a new account to the invitation (token) or referral link (code) it came from, runs the
// sign-up checks and records the referral as signed_up or not_eligible. It never blocks anything: an
// account too old to be "new", a self-referral by link or an unknown code just return nil. One referral
// per invitee: the first claim wins; an email invite beats a referral link (the web sends the invite).
func Claim(ctx context.Context, invitee uuid.UUID, token, code string, now time.Time) (*Referral, error) {
	if !GetSettings(ctx).Enabled {
		return nil, ErrDisabled
	}
	token, code = strings.TrimSpace(token), strings.ToUpper(strings.TrimSpace(code))
	if token == "" && code == "" {
		return nil, fmt.Errorf("%w: invite or ref is required", service.ErrValidation)
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var email, norm string
	var created time.Time
	if err := tx.QueryRow(ctx, "SELECT email, COALESCE(email_norm, ''), created_at FROM customer WHERE id = $1 AND status = 'active' FOR UPDATE", invitee).
		Scan(&email, &norm, &created); err != nil {
		return nil, fmt.Errorf("failed to read the account: %w", err)
	}
	// one referral per invitee, ever
	var existing uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM referral WHERE invitee_id = $1", invitee).Scan(&existing); err == nil {
		if token != "" {
			if err := cancelInvite(ctx, tx, token, email, ReasonOtherReferral); err != nil {
				return nil, err
			}
			if err := tx.Commit(ctx); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	isNew := now.Sub(created) <= claimWindow

	var r *Referral
	if token != "" {
		sc, err := sealedcontext.ConsumeTx(ctx, tx, token, email)
		if err != nil {
			return nil, err
		}
		if sc.Kind != KindPlatformInvite {
			return nil, sealedcontext.ErrNotFound
		}
		if err := tx.QueryRow(ctx, "SELECT id FROM referral WHERE token = $1 AND status = 'invited'", token).Scan(&existing); err != nil {
			return nil, fmt.Errorf("%w: this invitation was withdrawn", service.ErrConflict)
		}
		if r, err = loadReferral(ctx, tx, existing, true); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, "UPDATE referral SET invitee_id = $2, signed_up_at = $3, updated_at = now() WHERE id = $1", r.ID, invitee, now); err != nil {
			return nil, err
		}
	} else {
		var referrer uuid.UUID
		var org *uuid.UUID
		if err := tx.QueryRow(ctx, "SELECT customer_id, bonus_org_id FROM referral_link WHERE code = $1", code).Scan(&referrer, &org); err != nil {
			return nil, nil // unknown or rotated code: nothing to claim
		}
		if referrer == invitee || !isNew {
			return nil, nil // following your own link, or an existing user clicking a link: no record
		}
		id, err := uuid.NewV4()
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO referral (id, referrer_id, bonus_org_id, source, invitee_email, invitee_email_norm, invitee_id, status, signed_up_at, created_at, updated_at)
			VALUES ($1, $2, $3, 'link', $4, $5, $6, 'signed_up', $7, $7, $7)`, id, referrer, org, email, norm, invitee, now); err != nil {
			return nil, fmt.Errorf("failed to record the referral: %w", err)
		}
		if r, err = loadReferral(ctx, tx, id, true); err != nil {
			return nil, err
		}
	}

	reason, err := signupCheck(ctx, tx, r, invitee, norm, isNew)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		if err := setStatus(ctx, tx, r, StatusNotEligible, &reason, "not_eligible", "ended_at = $5", now); err != nil {
			return nil, err
		}
		if err := record(ctx, tx, r, "referral.not_eligible", systemActor, map[string]any{"reason": reason}); err != nil {
			return nil, err
		}
	} else {
		if err := setStatus(ctx, tx, r, StatusSignedUp, nil, "signed_up", ""); err != nil {
			return nil, err
		}
		if err := record(ctx, tx, r, "referral.signed_up", systemActor, nil); err != nil {
			return nil, err
		}
	}
	// other people's invitations to the same person are void now
	if _, err := tx.Exec(ctx, `UPDATE referral SET status = 'canceled', reason = 'other_referral', ended_at = $3, updated_at = now()
		WHERE invitee_email_norm = $1 AND status = 'invited' AND id <> $2`, norm, r.ID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// cancelInvite consumes an invitation that can't become a referral (the invitee already has one).
func cancelInvite(ctx context.Context, tx pgx.Tx, token, email, reason string) error {
	if _, err := sealedcontext.ConsumeTx(ctx, tx, token, email); err != nil {
		return nil //nolint:nilerr // an expired or foreign token: nothing to cancel
	}
	_, err := tx.Exec(ctx, "UPDATE referral SET status = 'canceled', reason = $2, ended_at = now(), updated_at = now() WHERE token = $1 AND status = 'invited'", token, reason)
	return err
}

// signupCheck runs the cheap abuse checks at sign-up (docs/REFERRALS.md, "Abuse"); "" = passes.
func signupCheck(ctx context.Context, q querier, r *Referral, invitee uuid.UUID, norm string, isNew bool) (string, error) {
	if !isNew {
		return ReasonExistingAccount, nil
	}
	if r.ReferrerID != nil {
		var refNorm string
		if err := q.QueryRow(ctx, "SELECT COALESCE(email_norm, '') FROM customer WHERE id = $1", *r.ReferrerID).Scan(&refNorm); err == nil {
			if refNorm == norm {
				return ReasonSelf, nil
			}
			d := domainOf(norm)
			if d != "" && d == domainOf(refNorm) && !isFreeMail(ctx, d) {
				return ReasonColleague, nil
			}
		}
	}
	var dup bool
	if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM customer WHERE email_norm = $1 AND id <> $2 AND created_at <= (SELECT created_at FROM customer WHERE id = $2))",
		norm, invitee).Scan(&dup); err != nil {
		return "", err
	}
	if dup {
		return ReasonExistingAccount, nil
	}
	if isDisposable(ctx, domainOf(norm)) {
		return ReasonDisposable, nil
	}
	if r.BonusOrgID == nil {
		return ReasonNoBonusOrg, nil
	}
	return "", nil
}

// --- reading ---------------------------------------------------------------------------------------------

// ListMine returns the referrals the user made, plus — for an organization they admin (org != nil) —
// every referral earning for that organization; newest first.
func ListMine(ctx context.Context, customer uuid.UUID, org *uuid.UUID) ([]*Referral, error) {
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get DB connection: %w", err)
	}
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT "+referralCols+referralFrom+
		" WHERE r.referrer_id = $1 OR ($2::uuid IS NOT NULL AND r.bonus_org_id = $2) ORDER BY r.created_at DESC LIMIT 500", customer, org)
	if err != nil {
		return nil, fmt.Errorf("failed to list referrals: %w", err)
	}
	list, err := collect(rows)
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		r.ReferrerEmail, r.PayingOrgID, r.InviteeID = "", nil, nil // customer view
		if r.Reason != nil && *r.Reason == ReasonReview {
			r.Reason = nil // the review queue is internal
		}
	}
	return list, attachBonus(ctx, conn, list)
}

func collect(rows pgx.Rows) ([]*Referral, error) {
	defer rows.Close()
	out := []*Referral{}
	for rows.Next() {
		r, err := scanReferral(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Terms is the Referral bonus for one organization: the formula, its slots and what it earned.
type Terms struct {
	Enabled      bool                      `json:"enabled"`
	MaxReferrals int                       `json:"maxReferrals"`
	HoldDays     int                       `json:"holdDays"`
	Rates        map[string]map[string]int `json:"rates"` // currency -> entitlement JSON name -> units per 100 major units
	MaxCounted   map[string]int64          `json:"maxCounted"`
	MinPayment   map[string]int64          `json:"minPayment"`
	Milestones   map[string]int            `json:"milestones"`   // entitlement JSON name -> active referrals needed
	PerReferrals map[string]int            `json:"perReferrals"` // entitlement JSON name -> +units for every N active referrals
	// PerReferralUnits: entitlement JSON name -> units each step adds (only those above 1 are listed)
	PerReferralUnits map[string]int `json:"perReferralUnits"`
	StepBonus        StepBonus      `json:"stepBonus"` // +percent on the rate-based bonus for every N active referrals
	ResumeDays       int            `json:"resumeDays"`
	Active           int            `json:"active"`       // slots used
	Waiting          int            `json:"waiting"`      // qualified, waiting for a slot
	Bonus            map[string]int `json:"bonus"`        // what referrals add now, by entitlement JSON name (ceiling not applied)
	Flags            []string       `json:"flags"`        // milestones granted now
	BoostPercent     int            `json:"boostPercent"` // the step bonus reached now (included in bonus)
}

func jsonName(col string) string {
	if f, ok := entitlement.GrantFeatureByColumn(col); ok {
		return f.JSON
	}
	return col
}

// TermsFor returns the program's terms and the organization's standing (org nil = terms only).
func TermsFor(ctx context.Context, org *uuid.UUID) (*Terms, error) {
	c, err := GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	s := GetSettings(ctx)
	t := &Terms{Enabled: s.Enabled, MaxReferrals: c.MaxReferrals, HoldDays: c.HoldDays, MaxCounted: c.MaxCounted, MinPayment: s.MinPayment,
		ResumeDays: s.ResumeDays, Rates: map[string]map[string]int{}, Milestones: map[string]int{}, PerReferrals: map[string]int{}, PerReferralUnits: map[string]int{}, StepBonus: c.StepBonus, Bonus: map[string]int{}, Flags: []string{}}
	for cur, rates := range c.Rates {
		m := map[string]int{}
		for f, r := range rates {
			if r > 0 {
				m[jsonName(f)] = r
			}
		}
		if len(m) > 0 {
			t.Rates[cur] = m
		}
	}
	for f, n := range c.Milestones {
		if n > 0 {
			t.Milestones[jsonName(f)] = n
		}
	}
	for f, n := range c.PerReferrals {
		if n > 0 {
			t.PerReferrals[jsonName(f)] = n
			if u := c.UnitsPerStep(f); u > 1 {
				t.PerReferralUnits[jsonName(f)] = u
			}
		}
	}
	if c.StepBonus.Every <= 0 || c.StepBonus.Percent <= 0 {
		t.StepBonus = StepBonus{}
	}
	if org == nil {
		return t, nil
	}
	conn, err := db.Get(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	if err := conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'active'), count(*) FILTER (WHERE status = 'waiting')
		FROM referral WHERE bonus_org_id = $1`, *org).Scan(&t.Active, &t.Waiting); err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, `SELECT feature, COALESCE(SUM(delta), 0), COALESCE(bool_or(flag), false) FROM entitlement_grant
		WHERE org_id = $1 AND status = 'active' AND source_kind IN ('referral', 'referral_milestone', 'referral_step', 'referral_boost', 'referral_contest') GROUP BY feature`, *org)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f string
		var d int
		var flag bool
		if err := rows.Scan(&f, &d, &flag); err != nil {
			return nil, err
		}
		if flag {
			t.Flags = append(t.Flags, jsonName(f))
		} else if d > 0 {
			t.Bonus[jsonName(f)] = d
		}
	}
	t.BoostPercent = c.StepBonus.BoostPercent(t.Active)
	return t, rows.Err()
}
