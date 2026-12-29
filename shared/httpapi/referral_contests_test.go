package httpapi_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testdb "github.com/lnk.by/shared/test/db"
)

// rawGet fetches a path anonymously and returns the body as text.
func rawGet(t *testing.T, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Contests end to end with the fake payment provider: off by default; switched on in the editor; a friend
// confirmed this month; "close period now"; review; the prize multiplies the bonus; the own-rank card asks
// for consent; the public lists never show emails and show a name only with consent.
func TestReferralContests(t *testing.T) {
	testdb.WithTables(t, append(referralTables, "referral_contest", "referral_contest_entry", "audit_log"), func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, nil)()
		alice := login(t, "alice@contest.test")
		orgA := createOrg(t, alice, "Alice Contest")
		status, _ := do(t, http.MethodPut, "/organizations/"+orgA+"/expected-country", alice, orgA, map[string]string{"expectedCountry": "IL"})
		require.Equal(t, http.StatusOK, status)

		// off by default
		status, rules := do(t, http.MethodGet, "/referral-contests/rules", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, rules["enabled"])
		status, me := do(t, http.MethodGet, "/referral-contests/me", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status, me)
		assert.Equal(t, false, me["enabled"])
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/close-now", root, "", map[string]string{"period": "month"})
		assert.Equal(t, http.StatusConflict, status, "contests are off")

		// switched on: monthly, one winner at 2× from 1 friend; no yearly contest
		contests := map[string]any{"enabled": true, "scopes": []string{"overall", "country"}, "maxMultiplier": 8, "excludedCountries": []string{},
			"periods": map[string]any{"month": map[string]any{"winners": 1, "multipliers": []float64{2}, "minQualified": 1},
				"year": map[string]any{"winners": 0, "multipliers": []float64{}, "minQualified": 10}}}
		// switching on needs the superadmin's confirmation that the rules were reviewed — and nothing is saved
		// without it (not even the settings sent along)
		status, refused := do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(map[string]any{"contests": contests}),
			"settings": map[string]any{"enabled": true, "maxValuePercent": 36}})
		assert.Equal(t, http.StatusBadRequest, status, refused)
		assert.Contains(t, refused["error"], "contest rules")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM platform_setting WHERE key = 'referral.max_value_percent' AND value = '36'"))
		contests["confirmRulesReviewed"] = true
		enableReferrals(t, root, map[string]any{"contests": contests})
		status, ev := do(t, http.MethodGet, "/admin/referral-bonus", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		saved := ev["config"].(map[string]any)["contests"].(map[string]any)
		assert.Equal(t, true, saved["enabled"])
		assert.NotEmpty(t, saved["since"], "the server records when contests were switched on")
		assert.NotEmpty(t, saved["rulesReviewedBy"], "and who confirmed the rules review")
		assert.NotEmpty(t, saved["rulesReviewedAt"])
		assert.Nil(t, saved["confirmRulesReviewed"], "the confirmation itself is input only")
		assert.Equal(t, true, saved["reawardOnRevocation"], "re-award is on by default")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_rules_reviewed'"))
		// changing the rules while on needs no new confirmation
		delete(contests, "confirmRulesReviewed")
		contests["autoApprove"] = false
		enableReferrals(t, root, map[string]any{"contests": contests})
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_rules_reviewed'"))
		status, rules = do(t, http.MethodGet, "/referral-contests/rules", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, rules["enabled"])
		assert.Equal(t, true, rules["reawardOnRevocation"])

		// a friend pays and is confirmed (the hold released)
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		bob := login(t, "bob@contestfriend.test")
		orgB := createOrg(t, bob, "Bob Friend")
		status, cl := do(t, http.MethodPost, "/referrals/claim", bob, "", map[string]string{"ref": link["code"].(string)})
		require.Equal(t, http.StatusOK, status, cl)
		refID := cl["referral"].(map[string]any)["id"].(string)
		fakeCheckout(t, bob, orgB, 1, "month", true)
		status, r := do(t, http.MethodPost, "/admin/referrals/"+refID+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status, r)
		require.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])

		// the own-rank card: #1 this month overall and in Israel
		status, me = do(t, http.MethodGet, "/referral-contests/me", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status, me)
		month := me["periods"].([]any)[0].(map[string]any)
		assert.Equal(t, float64(1), month["overall"].(map[string]any)["rank"])
		assert.Equal(t, float64(1), month["overall"].(map[string]any)["qualified"])
		assert.Equal(t, "IL", month["country"].(map[string]any)["country"])
		assert.Equal(t, float64(1), month["country"].(map[string]any)["rank"])

		// customers can't review
		status, _ = do(t, http.MethodGet, "/admin/referral-contests", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/close-now", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		// close now (test), twice → the second is refused
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/close-now", root, "", map[string]string{"period": "month"})
		require.Equal(t, http.StatusNoContent, status)
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/close-now", root, "", map[string]string{"period": "month"})
		assert.Equal(t, http.StatusConflict, status)
		status, list := doList(t, http.MethodGet, "/admin/referral-contests?status=proposed", root)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, list, 2, "overall + Israel")
		var overall, israel string
		for _, k := range list {
			if k["scope"] == "overall" {
				overall = k["id"].(string)
			} else {
				israel = k["id"].(string)
			}
			entries := k["entries"].([]any)
			require.Len(t, entries, 1)
			e := entries[0].(map[string]any)
			assert.Equal(t, orgA, e["orgId"])
			assert.Equal(t, "pending", e["prizeStatus"])
			assert.Equal(t, true, k["test"])
		}
		// pending: no prize yet; approved: 2× the rate-based bonus
		assert.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/"+overall+"/approve", root, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, float64(25+90+90), limits(t, alice, orgA)["maxShortURLs"])
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/"+overall+"/approve", root, "", nil)
		assert.Equal(t, http.StatusConflict, status)
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/"+israel+"/reject", root, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, float64(25+90+90), limits(t, alice, orgA)["maxShortURLs"], "overall and country prizes don't stack anyway")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_won'"))

		// the card shows the prize and asks how to announce
		status, me = do(t, http.MethodGet, "/referral-contests/me", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(2), me["multiplier"])
		consent := me["consent"].(map[string]any)
		assert.Equal(t, true, consent["ask"])
		prizes := me["prizes"].([]any)
		require.NotEmpty(t, prizes)

		// the public lists: anonymous until consent, never an email (Alice's dev-login name is her email)
		status, body := rawGet(t, "/referral-contests/leaderboard?period=month")
		require.Equal(t, http.StatusOK, status)
		assert.NotContains(t, body, "@")
		assert.NotContains(t, body, "Alice Contest")
		assert.Contains(t, body, `"country":"IL"`)

		// only an admin answers; "person" is refused while the profile name looks like an email
		status, _ = do(t, http.MethodPut, "/referral-contests/consent?orgId="+orgA, bob, "", map[string]string{"announce": "organization"})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = do(t, http.MethodPut, "/referral-contests/consent", alice, orgA, map[string]string{"announce": "nickname"})
		assert.Equal(t, http.StatusBadRequest, status, "a nickname needs a nickname")
		status, me = do(t, http.MethodPut, "/referral-contests/consent", alice, orgA, map[string]string{"announce": "organization"})
		require.Equal(t, http.StatusOK, status, me)
		assert.Equal(t, false, me["consent"].(map[string]any)["ask"])
		assert.Equal(t, "Alice Contest", me["consent"].(map[string]any)["publicName"])
		// test closes stay out of the public past winners; the live top 10 shows the name now
		status, lb := do(t, http.MethodGet, "/referral-contests/leaderboard?period=month", "", "", nil)
		require.Equal(t, http.StatusOK, status)
		top := lb["top"].([]any)
		require.Len(t, top, 1)
		assert.Equal(t, "Alice Contest", top[0].(map[string]any)["name"])
		assert.Empty(t, lb["pastWinners"])

		// standings for superadmins
		status, st := do(t, http.MethodGet, "/admin/referral-contests/standings?period=month", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		require.Len(t, st["entries"].([]any), 1)

		// revoke the prize → back to the plain bonus
		status, _ = do(t, http.MethodPost, "/admin/referral-contests/"+overall+"/entries/"+orgA+"/revoke", root, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])
	})
}
