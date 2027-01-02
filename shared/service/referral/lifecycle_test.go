package referral

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/sealedcontext"
	testdb "github.com/lnk.by/shared/test/db"
)

// lcTables are truncated around every lifecycle test (TRUNCATE … CASCADE also clears platform_setting,
// which references customer, so every test starts from the default settings).
var lcTables = []string{"customer", "organization", "membership", "platform_setting", "referral", "referral_link",
	"entitlement_grant", "sealed_context", "audit_log", "subscription", "payment"}

// lcCustomer adds an active customer created age ago.
func lcCustomer(t *testing.T, email string, age time.Duration) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	mustExec(t, "INSERT INTO customer (id, email, name, status, created_at) VALUES ($1, $2, $3, 'active', $4)",
		id, email, "Name of "+email, time.Now().Add(-age))
	return id
}

// lcOrg adds an active organization administered by admin.
func lcOrg(t *testing.T, name string, admin uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	mustExec(t, "INSERT INTO organization (id, name, status, expected_country) VALUES ($1, $2, 'active', 'IL')", id, name)
	mustExec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'admin')", admin, id)
	return id
}

func lcQuote(t *testing.T, currency string, amount int64, period string) []byte {
	return mustJSON(t, map[string]any{"currency": currency, "period": period, "amountMinor": amount})
}

// lcSubscribe gives org a live subscription at amount per period and its succeeded first payment; it
// returns the payment.
func lcSubscribe(t *testing.T, org uuid.UUID, currency string, amount int64, period string, at time.Time) uuid.UUID {
	t.Helper()
	sub := uuid.Must(uuid.NewV4())
	q := lcQuote(t, currency, amount, period)
	mustExec(t, `INSERT INTO subscription (id, org_id, plan, currency, period, status, quote, period_start, period_end, provider)
		VALUES ($1, $2, 1, $3, $4, 'active', $5, $6, $6::timestamptz + interval '30 days', 'fake')`, sub, org, currency, period, q, at)
	return lcPayment(t, org, "initial", amount, currency, period, at)
}

// lcPayment records a succeeded subscription payment of org (kind initial / renewal / proration).
func lcPayment(t *testing.T, org uuid.UUID, kind string, amount int64, currency, period string, at time.Time) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV4())
	mustExec(t, `INSERT INTO payment (id, org_id, subscription, kind, amount_minor, currency, quote, status, provider, created_at)
		VALUES ($1, $2, (SELECT id FROM subscription WHERE org_id = $2), $3, $4, $5, $6, 'succeeded', 'fake', $7)`,
		id, org, kind, amount, currency, lcQuote(t, currency, amount, period), at)
	return id
}

// lcRefund records a succeeded refund of amount (positive) of payment.
func lcRefund(t *testing.T, org, payment uuid.UUID, amount int64) {
	t.Helper()
	mustExec(t, `INSERT INTO payment (id, org_id, kind, amount_minor, currency, quote, status, provider, refund_of, reason)
		VALUES ($1, $2, 'refund', $3, 'USD', '{}', 'succeeded', 'fake', $4, 'test')`, uuid.Must(uuid.NewV4()), org, -amount, payment)
}

func lcTx(t *testing.T, f func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, withTx(ctx, func(tx pgx.Tx) error { return f(ctx, tx) }))
}

func lcPaid(t *testing.T, p Paid, now time.Time) {
	t.Helper()
	lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnPaidTx(ctx, tx, p, now) })
}

func lcEnded(t *testing.T, org uuid.UUID, now time.Time) {
	t.Helper()
	mustExec(t, "UPDATE subscription SET status = 'canceled' WHERE org_id = $1", org)
	lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnSubscriptionEndedTx(ctx, tx, org, now) })
}

func lcGet(t *testing.T, id uuid.UUID) *Referral {
	t.Helper()
	r, err := Get(context.Background(), id)
	require.NoError(t, err)
	return r
}

func reasonOf(r *Referral) string {
	if r.Reason == nil {
		return ""
	}
	return *r.Reason
}

// lcGrants are a referral's active rate grants by entitlement column.
func lcGrants(t *testing.T, id uuid.UUID) map[string]int {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT feature, delta FROM entitlement_grant WHERE source_kind = 'referral' AND source_id = $1 AND status = 'active'", id)
	require.NoError(t, err)
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var f string
		var d int
		require.NoError(t, rows.Scan(&f, &d))
		m[f] = d
	}
	require.NoError(t, rows.Err())
	return m
}

// lcAdminOrg is an organization by admins.
func lcAdminOrg(t *testing.T, admin uuid.UUID) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var org uuid.UUID
	require.NoError(t, conn.QueryRow(ctx, "SELECT organization_id FROM membership WHERE customer_id = $1 AND role = 'admin' LIMIT 1", admin).Scan(&org))
	return org
}

// jsonDeltas renames a Deltas map to entitlement JSON names (as Referral.Bonus and Entitlements.Bonus are).
func jsonDeltas(d map[string]int) map[string]int {
	out := map[string]int{}
	for f, v := range d {
		out[jsonName(f)] = v
	}
	return out
}

// lcSignedUp makes invitee (a new account) claim referrer's link and returns the referral.
func lcSignedUp(t *testing.T, referrer uuid.UUID, inviteeEmail string, now time.Time) (uuid.UUID, *Referral) {
	t.Helper()
	ctx := context.Background()
	link, _, err := GetLink(ctx, referrer, nil)
	require.NoError(t, err)
	invitee := lcCustomer(t, inviteeEmail, 0)
	r, err := Claim(ctx, invitee, "", link.Code, now)
	require.NoError(t, err)
	require.NotNil(t, r)
	return invitee, r
}

// lcActive takes a new referral of referrer through a first payment of amount USD a month and the hold.
// It returns the invitee, the paying organization, its payment and the referral.
func lcActive(t *testing.T, referrer uuid.UUID, inviteeEmail string, amount int64, now time.Time) (uuid.UUID, uuid.UUID, uuid.UUID, *Referral) {
	t.Helper()
	invitee, r := lcSignedUp(t, referrer, inviteeEmail, now)
	payer := lcOrg(t, "Payer of "+inviteeEmail, invitee)
	pay := lcSubscribe(t, payer, "USD", amount, "month", now)
	lcPaid(t, Paid{OrgID: payer, PaymentID: &pay, AmountMinor: amount, Currency: "USD"}, now)
	require.Equal(t, StatusOnHold, lcGet(t, r.ID).Status)
	got, err := ReleaseHoldNow(context.Background(), r.ID, now)
	require.NoError(t, err)
	return invitee, payer, pay, got
}

func auditCount(t *testing.T, action, objectID string) int {
	return testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = $1 AND object_id = $2", action, objectID)
}

// The whole life of a link referral: sign-up, qualifying payment, hold, activation, recompute on a
// renewal, pause when the subscription ends, resume on a new payment, end after the resume window.
func TestLifecycleByLink(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		c := DefaultConfig()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)

		link, created, err := GetLink(ctx, referrer, &bonus)
		require.NoError(t, err)
		assert.True(t, created)
		require.NotNil(t, link.BonusOrgID)
		assert.Equal(t, bonus, *link.BonusOrgID)
		assert.Len(t, link.Code, 8)
		assert.NotContains(t, link.Code, "0", "no look-alike characters")
		again, created, err := GetLink(ctx, referrer, nil)
		require.NoError(t, err)
		assert.False(t, created)
		assert.Equal(t, link.Code, again.Code)

		invitee := lcCustomer(t, "friend@other.test", 0)
		r, err := Claim(ctx, invitee, "", "  "+strings.ToLower(link.Code)+" ", now)
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, StatusSignedUp, r.Status)
		assert.Equal(t, "link", r.Source)
		assert.Equal(t, "f***@other.test", r.Invitee, "a link invitee is masked to the referrer")
		dup, err := Claim(ctx, invitee, "", link.Code, now)
		require.NoError(t, err)
		assert.Nil(t, dup, "one referral per invitee")

		// the first payment qualifies it: on hold for HoldDays
		payer := lcOrg(t, "Payer", invitee)
		pay := lcSubscribe(t, payer, "USD", 2900, "month", now)
		lcPaid(t, Paid{OrgID: payer, PaymentID: &pay, AmountMinor: 2900, Currency: "USD"}, now)
		got := lcGet(t, r.ID)
		assert.Equal(t, StatusOnHold, got.Status)
		assert.Nil(t, got.Reason)
		require.NotNil(t, got.HoldUntil)
		assert.WithinDuration(t, now.AddDate(0, 0, c.HoldDays), *got.HoldUntil, time.Second)
		assert.Equal(t, int64(2900), *got.CountedMinor)
		assert.Equal(t, payer, *got.PayingOrgID)
		assert.Empty(t, lcGrants(t, r.ID), "no bonus during the hold")

		// the job does nothing before the hold ends, activates after
		n, err := RunDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 0, n)
		n, err = RunDue(ctx, now.AddDate(0, 0, c.HoldDays))
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		got = lcGet(t, r.ID)
		assert.Equal(t, StatusActive, got.Status)
		assert.NotNil(t, got.ActivatedAt)
		assert.Equal(t, c.Deltas("USD", 2900), lcGrants(t, r.ID))
		assert.Equal(t, jsonDeltas(c.Deltas("USD", 2900)), got.Bonus)
		ent, err := entitlement.ForOrg(ctx, bonus)
		require.NoError(t, err)
		assert.Equal(t, withHostStep(jsonDeltas(c.Deltas("USD", 2900)), 1), ent.Bonus, "the bonus organization gets the capacity, and a monitored host per friend")

		// a renewal at a higher price recomputes; a yearly price of the same monthly value changes nothing
		renewal := lcPayment(t, payer, "renewal", 5000, "USD", "month", now.Add(time.Minute))
		lcPaid(t, Paid{OrgID: payer, PaymentID: &renewal, AmountMinor: 5000, Currency: "USD"}, now)
		assert.Equal(t, c.Deltas("USD", 5000), lcGrants(t, r.ID))
		assert.Equal(t, int64(5000), *lcGet(t, r.ID).CountedMinor)
		recomputed := auditCount(t, "referral.recomputed", r.ID.String())
		assert.Equal(t, 1, recomputed)
		lcPaid(t, Paid{OrgID: payer, PaymentID: &renewal, AmountMinor: 60000, Currency: "USD", Yearly: true}, now)
		assert.Equal(t, c.Deltas("USD", 5000), lcGrants(t, r.ID))
		assert.Equal(t, recomputed, auditCount(t, "referral.recomputed", r.ID.String()), "same value: not audited again")

		// the subscription ends: paused, the grants with it
		lcEnded(t, payer, now)
		got = lcGet(t, r.ID)
		assert.Equal(t, StatusSuspended, got.Status)
		assert.NotNil(t, got.SuspendedAt)
		assert.Empty(t, lcGrants(t, r.ID))
		ent, err = entitlement.ForOrg(ctx, bonus)
		require.NoError(t, err)
		assert.Empty(t, ent.Bonus)

		// the friend pays again within the resume window: active again, from the new price
		mustExec(t, "UPDATE subscription SET status = 'active', quote = $2 WHERE org_id = $1", payer, lcQuote(t, "USD", 900, "month"))
		again2 := lcPayment(t, payer, "initial", 900, "USD", "month", now.Add(2*time.Minute))
		lcPaid(t, Paid{OrgID: payer, PaymentID: &again2, AmountMinor: 900, Currency: "USD"}, now)
		got = lcGet(t, r.ID)
		assert.Equal(t, StatusActive, got.Status)
		assert.Nil(t, got.SuspendedAt)
		assert.Equal(t, c.Deltas("USD", 900), lcGrants(t, r.ID))
		assert.Equal(t, 1, auditCount(t, "referral.resumed", r.ID.String()))

		// paused again and not resumed within the window: ended for good
		lcEnded(t, payer, now)
		window := GetSettings(ctx).ResumeWindow
		_, err = RunDue(ctx, now.Add(window-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, StatusSuspended, lcGet(t, r.ID).Status, "still inside the window")
		n, err = RunDue(ctx, now.Add(window+time.Hour))
		require.NoError(t, err)
		assert.Equal(t, 1, n)
		got = lcGet(t, r.ID)
		assert.Equal(t, StatusEnded, got.Status)
		assert.NotNil(t, got.EndedAt)
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE source_id = $1 AND status <> 'ended'", r.ID))

		// the referrer sees it with the customer view (no invitee id, no paying organization)
		mine, err := ListMine(ctx, referrer, nil)
		require.NoError(t, err)
		require.Len(t, mine, 1)
		assert.Nil(t, mine[0].InviteeID)
		assert.Nil(t, mine[0].PayingOrgID)
		assert.Empty(t, mine[0].ReferrerEmail)
	})
}

// What keeps a signed-up referral from qualifying: a currency without rates, a payment below the
// minimum, a renewal covered by a discount (no payment), the referrer being in the paying organization.
func TestQualificationRules(t *testing.T) {
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		lcOrg(t, "Bonus", referrer)

		pay := func(email, currency string, amount int64, withPayment bool) *Referral {
			invitee, r := lcSignedUp(t, referrer, email, now)
			payer := lcOrg(t, "Payer "+email, invitee)
			p := lcSubscribe(t, payer, currency, amount, "month", now)
			paid := Paid{OrgID: payer, AmountMinor: amount, Currency: currency}
			if withPayment {
				paid.PaymentID = &p
			}
			lcPaid(t, paid, now)
			return lcGet(t, r.ID)
		}
		r := pay("ils@x.test", "ILS", 100000, true)
		assert.Equal(t, StatusSignedUp, r.Status)
		assert.Equal(t, ReasonCurrency, reasonOf(r))
		r = pay("cheap@x.test", "USD", 899, true)
		assert.Equal(t, StatusSignedUp, r.Status)
		assert.Equal(t, ReasonBelowMinimum, reasonOf(r))
		r = pay("free@x.test", "USD", 2900, false)
		assert.Equal(t, StatusSignedUp, r.Status)
		assert.Empty(t, reasonOf(r), "nothing charged: not a qualifying payment")
		// an annual plan counts its monthly equivalent: 108.00 / 12 = 9.00 qualifies
		invitee, yr := lcSignedUp(t, referrer, "yearly@x.test", now)
		payer := lcOrg(t, "Yearly payer", invitee)
		p := lcSubscribe(t, payer, "USD", 10800, "year", now)
		lcPaid(t, Paid{OrgID: payer, PaymentID: &p, AmountMinor: 10800, Currency: "USD", Yearly: true}, now)
		got := lcGet(t, yr.ID)
		assert.Equal(t, StatusOnHold, got.Status)
		assert.Equal(t, int64(900), *got.CountedMinor)

		// the referrer in the paying organization: not a new customer
		invitee, r2 := lcSignedUp(t, referrer, "team@x.test", now)
		shared := lcOrg(t, "Shared", invitee)
		mustExec(t, "INSERT INTO membership (customer_id, organization_id, role) VALUES ($1, $2, 'member')", referrer, shared)
		sp := lcSubscribe(t, shared, "USD", 2900, "month", now)
		lcPaid(t, Paid{OrgID: shared, PaymentID: &sp, AmountMinor: 2900, Currency: "USD"}, now)
		assert.Equal(t, StatusSignedUp, lcGet(t, r2.ID).Status)
	})
}

// More qualifying referrals in a month than referral.max_per_month wait for a superadmin: the job leaves
// them on hold, the referrer doesn't see the reason, Approve releases them.
func TestReviewAndApprove(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		for range GetSettings(ctx).MaxPerMonth {
			mustExec(t, "INSERT INTO referral (id, bonus_org_id, source, status, qualified_at) VALUES ($1, $2, 'link', 'ended', $3)",
				uuid.Must(uuid.NewV4()), bonus, now)
		}
		invitee, r := lcSignedUp(t, referrer, "friend@other.test", now)
		payer := lcOrg(t, "Payer", invitee)
		pay := lcSubscribe(t, payer, "USD", 2900, "month", now)
		lcPaid(t, Paid{OrgID: payer, PaymentID: &pay, AmountMinor: 2900, Currency: "USD"}, now)
		got := lcGet(t, r.ID)
		assert.Equal(t, StatusOnHold, got.Status)
		assert.Equal(t, ReasonReview, reasonOf(got))

		mine, err := ListMine(ctx, referrer, &bonus)
		require.NoError(t, err)
		var seen *Referral
		for _, x := range mine {
			if x.ID == r.ID {
				seen = x
			}
		}
		require.NotNil(t, seen)
		assert.Nil(t, seen.Reason, "the review queue is internal")

		after := now.AddDate(0, 0, 31)
		_, err = RunDue(ctx, after)
		require.NoError(t, err)
		assert.Equal(t, StatusOnHold, lcGet(t, r.ID).Status, "waits for review past the hold")

		approved, err := Approve(ctx, r.ID, after)
		require.NoError(t, err)
		assert.Equal(t, StatusActive, approved.Status, "the hold already ended: released at once")
		assert.Equal(t, jsonDeltas(DefaultConfig().Deltas("USD", 2900)), approved.Bonus)
		_, err = Approve(ctx, r.ID, after)
		assert.ErrorIs(t, err, service.ErrConflict)
		_, err = Approve(ctx, uuid.Must(uuid.NewV4()), after)
		assert.ErrorIs(t, err, service.ErrNotFound)
	})
}

// The cap of active referrals: one over it waits, and takes the slot when an active one pauses.
func TestCapWaitingAndFillSlots(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		c := DefaultConfig()
		c.MaxReferrals = 1
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, c))
		defer mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, DefaultConfig()))

		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		_, payer1, _, first := lcActive(t, referrer, "one@other.test", 2900, now)
		assert.Equal(t, StatusActive, first.Status)
		_, _, _, second := lcActive(t, referrer, "two@other.test", 900, now.Add(time.Second))
		assert.Equal(t, StatusWaiting, second.Status)
		assert.Empty(t, lcGrants(t, second.ID))

		terms, err := TermsFor(ctx, &bonus)
		require.NoError(t, err)
		assert.Equal(t, 1, terms.Active)
		assert.Equal(t, 1, terms.Waiting)
		assert.Equal(t, withHostStep(jsonDeltas(c.Deltas("USD", 2900)), 1), terms.Bonus)

		// the job leaves it waiting while the slot is taken
		n, err := RunDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "a waiting referral is looked at")
		assert.Equal(t, StatusWaiting, lcGet(t, second.ID).Status)

		// the first friend stops paying: its slot goes to the waiting one
		lcEnded(t, payer1, now)
		assert.Equal(t, StatusSuspended, lcGet(t, first.ID).Status)
		got := lcGet(t, second.ID)
		assert.Equal(t, StatusActive, got.Status)
		assert.Equal(t, c.Deltas("USD", 900), lcGrants(t, second.ID))
	})
}

// Refunds: only a refund of the payment the bonus follows matters; a partial one recomputes, one that
// leaves less than the minimum revokes (or, during the hold, disqualifies).
func TestRefunds(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		c := DefaultConfig()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		lcOrg(t, "Bonus", referrer)
		_, payer, first, r := lcActive(t, referrer, "friend@other.test", 2900, now.Add(-time.Hour))
		require.Equal(t, StatusActive, r.Status)
		_, err := ReleaseHoldNow(ctx, r.ID, now)
		assert.ErrorIs(t, err, service.ErrConflict, "not on hold any more")

		refund := func(p uuid.UUID, amount int64) {
			lcRefund(t, payer, p, amount)
			lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnRefundedTx(ctx, tx, payer, p, now) })
		}
		// a renewal is now the payment the bonus follows: refunding the first payment changes nothing
		renewal := lcPayment(t, payer, "renewal", 2900, "USD", "month", now)
		refund(first, 2900)
		assert.Equal(t, c.Deltas("USD", 2900), lcGrants(t, r.ID))

		// a partial refund of the renewal: the bonus follows what is left
		refund(renewal, 1000)
		assert.Equal(t, c.Deltas("USD", 1900), lcGrants(t, r.ID))
		assert.Equal(t, int64(1900), *lcGet(t, r.ID).CountedMinor)
		// running it again for the same refund changes nothing
		lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnRefundedTx(ctx, tx, payer, renewal, now) })
		assert.Equal(t, c.Deltas("USD", 1900), lcGrants(t, r.ID))

		// another refund leaves 4.00 < the 9.00 minimum: revoked
		refund(renewal, 1500)
		got := lcGet(t, r.ID)
		assert.Equal(t, StatusRevoked, got.Status)
		assert.Equal(t, ReasonRefunded, reasonOf(got))
		assert.Empty(t, lcGrants(t, r.ID))
		assert.Equal(t, len(c.Deltas("USD", 1900)), testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE source_id = $1 AND status = 'revoked'", r.ID))

		// during the hold, a full refund means it never qualifies
		invitee2, held := lcSignedUp(t, referrer, "held@other.test", now)
		payer2 := lcOrg(t, "Payer 2", invitee2)
		p2 := lcSubscribe(t, payer2, "USD", 2900, "month", now)
		lcPaid(t, Paid{OrgID: payer2, PaymentID: &p2, AmountMinor: 2900, Currency: "USD"}, now)
		lcRefund(t, payer2, p2, 2900)
		lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnRefundedTx(ctx, tx, payer2, p2, now) })
		got = lcGet(t, held.ID)
		assert.Equal(t, StatusNotEligible, got.Status)
		assert.Equal(t, ReasonRefunded, reasonOf(got))

		// an organization without subscription payments: nothing to do
		lcTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return OnRefundedTx(ctx, tx, uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4()), now)
		})
	})
}

// Releasing a hold checks the payment still stands and the subscription is still live.
func TestReleaseHoldChecks(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		lcOrg(t, "Bonus", referrer)
		hold := func(email string) (uuid.UUID, uuid.UUID, *Referral) {
			invitee, r := lcSignedUp(t, referrer, email, now)
			payer := lcOrg(t, "Payer "+email, invitee)
			p := lcSubscribe(t, payer, "USD", 2900, "month", now)
			lcPaid(t, Paid{OrgID: payer, PaymentID: &p, AmountMinor: 2900, Currency: "USD"}, now)
			return payer, p, r
		}
		_, p1, r1 := hold("failed@other.test")
		mustExec(t, "UPDATE payment SET status = 'failed' WHERE id = $1", p1)
		got, err := ReleaseHoldNow(ctx, r1.ID, now)
		require.NoError(t, err)
		assert.Equal(t, StatusNotEligible, got.Status)
		assert.Equal(t, ReasonRefunded, reasonOf(got))

		payer2, _, r2 := hold("gone@other.test")
		mustExec(t, "UPDATE subscription SET status = 'canceled' WHERE org_id = $1", payer2)
		got, err = ReleaseHoldNow(ctx, r2.ID, now)
		require.NoError(t, err)
		assert.Equal(t, StatusNotEligible, got.Status)
		assert.Equal(t, ReasonStoppedPaying, reasonOf(got))

		// the subscription ends during the hold (billing's hook): not eligible either
		payer3, _, r3 := hold("ended@other.test")
		lcEnded(t, payer3, now)
		got = lcGet(t, r3.ID)
		assert.Equal(t, StatusNotEligible, got.Status)
		assert.Equal(t, ReasonStoppedPaying, reasonOf(got))
	})
}

// When the paying subscription ends but the invitee admins another paying organization, the referral moves
// there and follows its price.
func TestMoveToOtherSubscription(t *testing.T) {
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		c := DefaultConfig()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		lcOrg(t, "Bonus", referrer)
		invitee, payer, _, r := lcActive(t, referrer, "friend@other.test", 2900, now)
		require.Equal(t, StatusActive, r.Status)

		other := lcOrg(t, "Other", invitee)
		op := lcSubscribe(t, other, "USD", 5000, "month", now.Add(time.Minute))
		lcRefund(t, other, op, 1000) // its latest payment was partly refunded: 40.00 counts
		lcEnded(t, payer, now)

		got := lcGet(t, r.ID)
		assert.Equal(t, StatusActive, got.Status)
		assert.Equal(t, other, *got.PayingOrgID)
		assert.Equal(t, int64(4000), *got.CountedMinor)
		assert.Equal(t, c.Deltas("USD", 4000), lcGrants(t, r.ID))
	})
}

// Invitations by email: validation, limits, the invitation page, withdrawal, claiming with the token, and
// the other invitations to the same person being voided.
func TestInviteWithdrawAndClaimByToken(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		other := lcCustomer(t, "other@corp.test", 0)
		otherOrg := lcOrg(t, "Other bonus", other)

		_, _, err := Invite(ctx, referrer, bonus, "not an email", now)
		assert.ErrorIs(t, err, service.ErrValidation)
		_, _, err = Invite(ctx, referrer, otherOrg, "x@y.test", now)
		assert.ErrorIs(t, err, service.ErrForbidden, "only an admin of the bonus organization")
		_, _, err = Invite(ctx, referrer, bonus, "R.E.F+x@ACME.test", now)
		assert.NoError(t, err, "dots only fold on gmail.com: a different address")
		_, _, err = Invite(ctx, referrer, bonus, "ref+promo@acme.test", now)
		assert.ErrorIs(t, err, service.ErrValidation, "own address, tagged")

		// someone else invited the same person over 30 days ago (an address is invited once a month)
		_, otherToken, err := Invite(ctx, other, otherOrg, "friend@other.test", now.AddDate(0, 0, -31))
		require.NoError(t, err)
		r, token, err := Invite(ctx, referrer, bonus, "Friend <friend@other.test>", now)
		require.NoError(t, err)
		assert.Equal(t, StatusInvited, r.Status)
		assert.Equal(t, "friend@other.test", r.Invitee, "an invite shows the address the referrer typed")
		assert.NotEmpty(t, token)
		_, _, err = Invite(ctx, referrer, bonus, "friend@other.test", now)
		assert.ErrorIs(t, err, service.ErrConflict, "invited recently")

		info, err := DescribeInvite(ctx, token)
		require.NoError(t, err)
		assert.Equal(t, "friend@other.test", info.Email)
		assert.Equal(t, "Name of ref@acme.test", info.Referrer)
		assert.False(t, info.Expired)
		_, err = DescribeInvite(ctx, "no-such-token")
		assert.Error(t, err)

		// withdraw: only the referrer, only while nobody accepted it
		w, wToken, err := Invite(ctx, referrer, bonus, "later@other.test", now)
		require.NoError(t, err)
		assert.ErrorIs(t, Withdraw(ctx, other, w.ID), service.ErrNotFound)
		require.NoError(t, Withdraw(ctx, referrer, w.ID))
		got := lcGet(t, w.ID)
		assert.Equal(t, StatusCanceled, got.Status)
		assert.Equal(t, ReasonWithdrawn, reasonOf(got))
		_, err = sealedcontext.Get(ctx, wToken)
		assert.Error(t, err, "the token is gone")
		assert.ErrorIs(t, Withdraw(ctx, referrer, w.ID), service.ErrConflict)

		invitee := lcCustomer(t, "friend@other.test", 0)
		_, err = Claim(ctx, invitee, "", "", now)
		assert.ErrorIs(t, err, service.ErrValidation)
		claimed, err := Claim(ctx, invitee, token, "", now)
		require.NoError(t, err)
		require.NotNil(t, claimed)
		assert.Equal(t, r.ID, claimed.ID)
		assert.Equal(t, StatusSignedUp, claimed.Status)
		assert.NotNil(t, lcGet(t, r.ID).SignedUpAt)

		list, total, err := AdminList(ctx, AdminFilter{Org: &otherOrg})
		require.NoError(t, err)
		require.Equal(t, 1, total)
		assert.Equal(t, StatusCanceled, list[0].Status)
		assert.Equal(t, ReasonOtherReferral, reasonOf(list[0]))

		// the voided invitation's link is consumed without a second referral
		again, err := Claim(ctx, invitee, otherToken, "", now)
		require.NoError(t, err)
		assert.Nil(t, again)

		// the superadmin list filters by status and by email
		list, total, err = AdminList(ctx, AdminFilter{Status: StatusSignedUp, Query: "FRIEND@"})
		require.NoError(t, err)
		assert.Equal(t, 1, total)
		assert.Equal(t, r.ID, list[0].ID)
		assert.Equal(t, "ref@acme.test", list[0].ReferrerEmail)
		_, total, err = AdminList(ctx, AdminFilter{Status: StatusActive})
		require.NoError(t, err)
		assert.Equal(t, 0, total)
	})
}

// The daily invitation limit (referral.invites_per_day).
func TestInviteDailyLimit(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		mustExec(t, "INSERT INTO platform_setting (key, value) VALUES ('referral.invites_per_day', '1')")
		_, _, err := Invite(ctx, referrer, bonus, "a@other.test", now)
		require.NoError(t, err)
		_, _, err = Invite(ctx, referrer, bonus, "b@other.test", now)
		assert.ErrorIs(t, err, ErrTooManyInvites)
		// a day later it is allowed again
		_, _, err = Invite(ctx, referrer, bonus, "b@other.test", now.Add(25*time.Hour))
		assert.NoError(t, err)
	})
}

// The sign-up checks that make a referral not eligible.
func TestSignupChecks(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		lcOrg(t, "Bonus", referrer)
		gmailReferrer := lcCustomer(t, "someone@gmail.com", 0)
		lcOrg(t, "Gmail bonus", gmailReferrer)
		orphan := lcCustomer(t, "orphan@solo.test", 0) // admins no organization

		claimInvite := func(by uuid.UUID, email string, age time.Duration) *Referral {
			t.Helper()
			_, token, err := Invite(ctx, by, lcAdminOrg(t, by), email, now)
			require.NoError(t, err)
			invitee := lcCustomer(t, email, age)
			r, err := Claim(ctx, invitee, token, "", now)
			require.NoError(t, err)
			require.NotNil(t, r)
			return r
		}
		cases := []struct {
			by     uuid.UUID
			email  string
			age    time.Duration
			status string
			reason string
		}{
			{referrer, "colleague@acme.test", 0, StatusNotEligible, ReasonColleague},
			{referrer, "temp@mailinator.com", 0, StatusNotEligible, ReasonDisposable},
			{referrer, "old@other.test", 4 * 24 * time.Hour, StatusNotEligible, ReasonExistingAccount},
			{gmailReferrer, "friend@gmail.com", 0, StatusSignedUp, ""}, // same free-mail domain is not a colleague
		}
		for _, tc := range cases {
			r := claimInvite(tc.by, tc.email, tc.age)
			assert.Equal(t, tc.status, r.Status, tc.email)
			assert.Equal(t, tc.reason, reasonOf(r), tc.email)
		}

		// a second account of someone who already has one (same normalized address)
		lcCustomer(t, "twin@other.test", 0)
		mustExec(t, "UPDATE customer SET status = 'deleted' WHERE email = 'twin@other.test'")
		r := claimInvite(referrer, "Twin+2@other.test", 0)
		assert.Equal(t, ReasonExistingAccount, reasonOf(r))

		// a link with no bonus organization
		link, _, err := GetLink(ctx, orphan, nil)
		require.NoError(t, err)
		assert.Nil(t, link.BonusOrgID)
		invitee := lcCustomer(t, "solo-friend@other.test", 0)
		r, err = Claim(ctx, invitee, "", link.Code, now)
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, ReasonNoBonusOrg, reasonOf(r))

		// links never record self-referrals, existing accounts or unknown codes
		self, err := Claim(ctx, orphan, "", link.Code, now)
		require.NoError(t, err)
		assert.Nil(t, self)
		old := lcCustomer(t, "old2@other.test", 4*24*time.Hour)
		none, err := Claim(ctx, old, "", link.Code, now)
		require.NoError(t, err)
		assert.Nil(t, none)
		fresh := lcCustomer(t, "fresh@other.test", 0)
		none, err = Claim(ctx, fresh, "", "NOSUCHCD", now)
		require.NoError(t, err)
		assert.Nil(t, none)
	})
}

// The referral link: its bonus organization, rotation and short link.
func TestLinkManagement(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		first := lcOrg(t, "First", referrer)
		second := lcOrg(t, "Second", referrer)
		stranger := lcCustomer(t, "stranger@x.test", 0)
		foreign := lcOrg(t, "Foreign", stranger)

		// a default org the user doesn't admin falls back to the first one they admin
		link, created, err := GetLink(ctx, referrer, &foreign)
		require.NoError(t, err)
		assert.True(t, created)
		assert.Equal(t, first, *link.BonusOrgID)

		_, err = SetLinkOrg(ctx, referrer, foreign)
		assert.ErrorIs(t, err, service.ErrForbidden)
		link, err = SetLinkOrg(ctx, referrer, second)
		require.NoError(t, err)
		assert.Equal(t, second, *link.BonusOrgID)

		key := "ref-short"
		require.NoError(t, SetLinkShortKey(ctx, referrer, &key))
		link, _, err = GetLink(ctx, referrer, nil)
		require.NoError(t, err)
		require.NotNil(t, link.ShortKey)
		assert.Equal(t, key, *link.ShortKey)

		old := link.Code
		rotated, err := RotateLink(ctx, referrer)
		require.NoError(t, err)
		assert.NotEqual(t, old, rotated.Code)
		assert.Equal(t, second, *rotated.BonusOrgID, "the bonus organization stays")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.link_rotated'"))

		// the old code stops working, the new one earns for the second organization
		invitee := lcCustomer(t, "friend@other.test", 0)
		none, err := Claim(ctx, invitee, "", old, now)
		require.NoError(t, err)
		assert.Nil(t, none)
		r, err := Claim(ctx, invitee, "", rotated.Code, now)
		require.NoError(t, err)
		require.NotNil(t, r)
		assert.Equal(t, second, *r.BonusOrgID)
	})
}

// Superadmin revocation, a blocked invitee and a deleted organization.
func TestRevokeBlockAndOrgDeleted(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		c := DefaultConfig()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)

		// an invitation is revoked together with its token
		inv, token, err := Invite(ctx, referrer, bonus, "invited@other.test", now)
		require.NoError(t, err)
		got, err := Revoke(ctx, inv.ID, now)
		require.NoError(t, err)
		assert.Equal(t, StatusRevoked, got.Status)
		assert.Equal(t, ReasonSuperadmin, reasonOf(got))
		_, err = sealedcontext.Get(ctx, token)
		assert.Error(t, err)
		_, err = Revoke(ctx, inv.ID, now)
		assert.ErrorIs(t, err, service.ErrConflict, "already revoked")

		// an active referral loses its bonus
		_, _, _, active := lcActive(t, referrer, "active@other.test", 2900, now)
		require.Equal(t, c.Deltas("USD", 2900), lcGrants(t, active.ID))
		got, err = Revoke(ctx, active.ID, now)
		require.NoError(t, err)
		assert.Equal(t, StatusRevoked, got.Status)
		assert.Empty(t, got.Bonus)

		// a blocked invitee's referral is revoked; one without a referral is ignored
		blocked, r := lcSignedUp(t, referrer, "blocked@other.test", now)
		require.NoError(t, OnInviteeBlocked(ctx, blocked, now))
		got = lcGet(t, r.ID)
		assert.Equal(t, StatusRevoked, got.Status)
		assert.Equal(t, ReasonInviteeBlocked, reasonOf(got))
		require.NoError(t, OnInviteeBlocked(ctx, uuid.Must(uuid.NewV4()), now))

		// the bonus organization is deleted: what earns for it ends
		_, pending := lcSignedUp(t, referrer, "pending@other.test", now)
		lcTx(t, func(ctx context.Context, tx pgx.Tx) error { return OnOrgDeletedTx(ctx, tx, bonus, now) })
		got = lcGet(t, pending.ID)
		assert.Equal(t, StatusEnded, got.Status)
		assert.Equal(t, ReasonOrgDeleted, reasonOf(got))
		assert.Equal(t, StatusRevoked, lcGet(t, active.ID).Status, "a finished referral is left alone")
	})
}

// Resync applies a changed formula to existing bonuses at once (milestones included) and is idempotent.
func TestResync(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		defer mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, DefaultConfig()))
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		_, _, _, r := lcActive(t, referrer, "friend@other.test", 2900, now)
		require.Equal(t, StatusActive, r.Status)

		res, err := Resync(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, ResyncResult{Organizations: 1}, res, "nothing changed in the formula")

		c := DefaultConfig()
		c.Rates["USD"]["max_short_urls"] = 2000
		c.Milestones["custom_keys"] = 1
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, c))
		res, err = Resync(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, ResyncResult{Organizations: 1, Changed: 1}, res)
		assert.Equal(t, c.Deltas("USD", 2900), lcGrants(t, r.ID))
		assert.Equal(t, 580, lcGrants(t, r.ID)["max_short_urls"])
		ent, err := entitlement.ForOrg(ctx, bonus)
		require.NoError(t, err)
		assert.Contains(t, ent.BonusFlags, "customKeys", "a milestone at one active referral")

		terms, err := TermsFor(ctx, &bonus)
		require.NoError(t, err)
		assert.Equal(t, []string{"customKeys"}, terms.Flags)
		assert.Equal(t, 580, terms.Bonus["maxShortURLs"])

		res, err = Resync(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 0, res.Changed, "idempotent")

		// the milestone ends with the last active referral
		_, err = Revoke(ctx, r.ID, now)
		require.NoError(t, err)
		ent, err = entitlement.ForOrg(ctx, bonus)
		require.NoError(t, err)
		assert.Empty(t, ent.BonusFlags)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.milestone_ended'"))
	})
}

// The program switched off: no new invitations or claims.
func TestDisabled(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		mustExec(t, "INSERT INTO platform_setting (key, value) VALUES ('referral.enabled', 'off')")
		_, _, err := Invite(ctx, referrer, bonus, "a@other.test", now)
		assert.ErrorIs(t, err, ErrDisabled)
		_, err = Claim(ctx, referrer, "", "ANYCODE1", now)
		assert.ErrorIs(t, err, ErrDisabled)
		terms, err := TermsFor(ctx, nil)
		require.NoError(t, err)
		assert.False(t, terms.Enabled)
	})
}

// TermsFor (no organization) presents the formula by entitlement JSON names, leaving out what is off.
func TestTermsFormula(t *testing.T) {
	terms, err := TermsFor(context.Background(), nil)
	require.NoError(t, err)
	c := DefaultConfig()
	assert.Equal(t, c.MaxReferrals, terms.MaxReferrals)
	assert.Equal(t, 1000, terms.Rates["USD"]["maxShortURLs"])
	assert.Equal(t, 3, terms.Milestones["customKeys"])
	assert.Equal(t, 10, terms.PerReferrals["maxApiTokens"])
	assert.Equal(t, map[string]int{"assistantQuestionsMonthly": 50}, terms.PerReferralUnits, "only units above 1 are listed")
	assert.Equal(t, c.StepBonus, terms.StepBonus)
	assert.Equal(t, int64(900), terms.MinPayment["USD"])
	raw, err := json.Marshal(terms)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "max_short_urls", "column names never leak")
}

// lcOrgGrants are an organization's active grants of kind by entitlement column.
func lcOrgGrants(t *testing.T, org uuid.UUID, kind string) map[string]int {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	rows, err := conn.Query(ctx, "SELECT feature, delta FROM entitlement_grant WHERE org_id = $1 AND source_kind = $2 AND status = 'active'", org, kind)
	require.NoError(t, err)
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var f string
		var d int
		require.NoError(t, rows.Scan(&f, &d))
		m[f] = d
	}
	require.NoError(t, rows.Err())
	return m
}

// Per-referral steps and the step bonus follow the number of active referrals and the sum of their rate
// grants; they end with the last active referral.
func TestStepsAndStepBonusGrants(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, lcTables, func() {
		c := DefaultConfig()
		c.PerReferrals = map[string]int{"max_api_tokens": 1}
		c.PerReferralUnits = map[string]int{}
		c.StepBonus = StepBonus{Every: 1, Percent: 50, MaxSteps: 1}
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, c))
		defer mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", mustJSON(t, DefaultConfig()))

		boostOf := func(rates ...map[string]int) map[string]int {
			sum := map[string]int{}
			for _, r := range rates {
				for f, d := range r {
					sum[f] += d
				}
			}
			out := map[string]int{}
			for f, d := range sum {
				if n := d * 50 / 100; n > 0 {
					out[f] = n
				}
			}
			return out
		}

		now := time.Now().UTC()
		referrer := lcCustomer(t, "ref@acme.test", 0)
		bonus := lcOrg(t, "Bonus", referrer)
		_, _, _, r1 := lcActive(t, referrer, "one@other.test", 2900, now)
		require.Equal(t, StatusActive, r1.Status)
		assert.Equal(t, map[string]int{"max_api_tokens": 1}, lcOrgGrants(t, bonus, "referral_step"))
		assert.Equal(t, boostOf(c.Deltas("USD", 2900)), lcOrgGrants(t, bonus, "referral_boost"))

		_, _, _, r2 := lcActive(t, referrer, "two@other.test", 900, now)
		require.Equal(t, StatusActive, r2.Status)
		assert.Equal(t, map[string]int{"max_api_tokens": 2}, lcOrgGrants(t, bonus, "referral_step"))
		assert.Equal(t, boostOf(c.Deltas("USD", 2900), c.Deltas("USD", 900)), lcOrgGrants(t, bonus, "referral_boost"),
			"max steps 1: still +50 %, of both referrals' rate grants")
		assert.Equal(t, 2, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.step_changed'"))

		terms, err := TermsFor(ctx, &bonus)
		require.NoError(t, err)
		assert.Equal(t, 50, terms.BoostPercent)
		assert.Equal(t, 2, terms.Bonus["maxApiTokens"])

		_, err = Revoke(ctx, r1.ID, now)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"max_api_tokens": 1}, lcOrgGrants(t, bonus, "referral_step"))
		assert.Equal(t, boostOf(c.Deltas("USD", 900)), lcOrgGrants(t, bonus, "referral_boost"))
		_, err = Revoke(ctx, r2.ID, now)
		require.NoError(t, err)
		assert.Empty(t, lcOrgGrants(t, bonus, "referral_step"))
		assert.Empty(t, lcOrgGrants(t, bonus, "referral_boost"))
	})
}

// withHostStep adds the per-friend monitored-host step (docs/LINK_HEALTH.md) to an expected bonus.
func withHostStep(m map[string]int, active int) map[string]int {
	out := make(map[string]int, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out["maxMonitoredHosts"] = active
	return out
}
