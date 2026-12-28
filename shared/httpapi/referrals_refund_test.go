package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/payment"
	testdb "github.com/lnk.by/shared/test/db"
)

// Refunds of an invitee's payment take the bonus away or shrink it (docs/REFERRALS.md, "Refunds").
func TestReferralRefunds(t *testing.T) {
	testdb.WithTables(t, append(referralTables, "audit_log"), func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, nil)()
		alice := login(t, "alice@refref.test")
		orgA := createOrg(t, alice, "Alice Refunds")
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		code := link["code"].(string)

		// invitee signs up through Alice's link with an org of their own
		invitee := func(email string) (token, org, id string) {
			t.Helper()
			token = login(t, email)
			org = createOrg(t, token, email)
			status, cl := do(t, http.MethodPost, "/referrals/claim", token, "", map[string]string{"ref": code})
			require.Equal(t, http.StatusOK, status, cl)
			return token, org, cl["referral"].(map[string]any)["id"].(string)
		}
		referral := func(id string) map[string]any {
			t.Helper()
			for _, r := range myReferrals(t, alice, orgA) {
				if r["id"] == id {
					return r
				}
			}
			t.Fatalf("referral %s not listed", id)
			return nil
		}
		refund := func(pid string, body map[string]any) (int, map[string]any) {
			t.Helper()
			return do(t, http.MethodPost, "/admin/payments/"+pid+"/refunds", root, "", body)
		}
		release := func(id string) {
			t.Helper()
			status, r := do(t, http.MethodPost, "/admin/referrals/"+id+"/release-hold", root, "", nil)
			require.Equal(t, http.StatusOK, status, r)
			require.Equal(t, "active", r["status"])
		}
		links := func() float64 { return limits(t, alice, orgA)["maxShortURLs"].(float64) }
		lastPayment := func(org, kind string) string {
			t.Helper()
			status, page := do(t, http.MethodGet, "/admin/payments?kind="+kind+"&org="+org, root, "", nil)
			require.Equal(t, http.StatusOK, status)
			return paymentsOf(t, page)[0]["id"].(string)
		}
		audits := func(action string) int {
			return testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = $1", action)
		}

		// --- Bob: refunded during the hold → doesn't qualify ---
		bob, orgB, bobRef := invitee("bob@bobref.test")
		bobPay := fakeCheckout(t, bob, orgB, 1, "month", true)
		require.Equal(t, "on_hold", referral(bobRef)["status"])

		// a failed refund changes nothing
		payment.FakeFailRefunds.Store(true)
		status, _ := refund(bobPay, map[string]any{"reason": "will fail"})
		payment.FakeFailRefunds.Store(false)
		require.Equal(t, http.StatusPaymentRequired, status)
		assert.Equal(t, "on_hold", referral(bobRef)["status"])

		status, res := refund(bobPay, map[string]any{"reason": "customer asked", "idempotencyKey": "bob-1"})
		require.Equal(t, http.StatusOK, status, res)
		r := referral(bobRef)
		assert.Equal(t, "not_eligible", r["status"])
		assert.Equal(t, "refunded", r["reason"])
		assert.Equal(t, 1, audits("referral.not_eligible"))
		// a replay changes nothing
		status, res = refund(bobPay, map[string]any{"reason": "customer asked", "idempotencyKey": "bob-1"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, res["replayed"])
		assert.Equal(t, "not_eligible", referral(bobRef)["status"])
		assert.Equal(t, 1, audits("referral.not_eligible"))

		// --- Carol: Pro ($29) active, then partial refunds ---
		carol, orgC, carolRef := invitee("carol@carolref.test")
		carolPay := fakeCheckout(t, carol, orgC, 2, "month", true)
		release(carolRef)
		require.Equal(t, float64(25+290), links())

		// a refund of an unrelated organization's payment changes nothing
		dan := login(t, "dan@danref.test")
		orgD := createOrg(t, dan, "Dan Unrelated")
		danPay := fakeCheckout(t, dan, orgD, 2, "month", true)
		status, _ = refund(danPay, map[string]any{"reason": "unrelated"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(25+290), links())

		// $10 back → the bonus follows the $19 left: +190 links
		recomputed := audits("referral.recomputed")
		status, _ = refund(carolPay, map[string]any{"amount": 1000, "reason": "partial", "idempotencyKey": "carol-1"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "active", referral(carolRef)["status"])
		assert.Equal(t, float64(25+190), links())
		assert.Equal(t, recomputed+1, audits("referral.recomputed"))
		// a replay changes nothing
		status, res = refund(carolPay, map[string]any{"amount": 1000, "reason": "partial", "idempotencyKey": "carol-1"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, res["replayed"])
		assert.Equal(t, float64(25+190), links())
		assert.Equal(t, recomputed+1, audits("referral.recomputed"))

		// another $11 back → $8 left, below the $9 minimum → revoked
		status, _ = refund(carolPay, map[string]any{"amount": 1100, "reason": "more"})
		require.Equal(t, http.StatusOK, status)
		r = referral(carolRef)
		assert.Equal(t, "revoked", r["status"])
		assert.Equal(t, "refunded", r["reason"])
		assert.Equal(t, float64(25), links())
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE source_id = $1 AND status = 'active'", carolRef))

		// --- Erin: active Starter, renewed; refunds of the earlier and then the current payment ---
		erin, orgE, erinRef := invitee("erin@erinref.test")
		erinFirst := fakeCheckout(t, erin, orgE, 1, "month", true)
		release(erinRef)
		require.Equal(t, float64(25+90), links())
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+orgE, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		erinRenewal := lastPayment(orgE, "renewal")

		// the first payment's period is over: the renewal funds the bonus, so nothing changes
		status, _ = refund(erinFirst, map[string]any{"reason": "old period"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "active", referral(erinRef)["status"])
		assert.Equal(t, float64(25+90), links())

		// a full refund of the payment the bonus follows → revoked
		revoked := audits("referral.revoked")
		status, _ = refund(erinRenewal, map[string]any{"reason": "full"})
		require.Equal(t, http.StatusOK, status)
		r = referral(erinRef)
		assert.Equal(t, "revoked", r["status"])
		assert.Equal(t, "refunded", r["reason"])
		assert.Equal(t, float64(25), links())
		assert.Equal(t, revoked+1, audits("referral.revoked"))
	})
}

// A partial refund during the hold is remembered: the bonus starts from what is left.
func TestReferralPartialRefundDuringHold(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, nil)()
		alice := login(t, "alice@hold.test")
		orgA := createOrg(t, alice, "Alice Hold")
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		frank := login(t, "frank@frankref.test")
		orgF := createOrg(t, frank, "Frank Co")
		status, cl := do(t, http.MethodPost, "/referrals/claim", frank, "", map[string]string{"ref": link["code"].(string)})
		require.Equal(t, http.StatusOK, status)
		id := cl["referral"].(map[string]any)["id"].(string)
		pid := fakeCheckout(t, frank, orgF, 2, "month", true)

		status, _ = do(t, http.MethodPost, "/admin/payments/"+pid+"/refunds", root, "", map[string]any{"amount": 900, "reason": "partial"})
		require.Equal(t, http.StatusOK, status)
		list := myReferrals(t, alice, orgA)
		require.Len(t, list, 1)
		assert.Equal(t, "on_hold", list[0]["status"], "$20 left is still above the minimum")

		status, r := do(t, http.MethodPost, "/admin/referrals/"+id+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status, r)
		assert.Equal(t, "active", r["status"])
		assert.Equal(t, float64(25+200), limits(t, alice, orgA)["maxShortURLs"], "from the $20 left, not the $29 price")
	})
}
