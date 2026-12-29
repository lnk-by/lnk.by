package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

// sealedToken reads the platform invitation sent to email (the token travels only in the email).
func sealedToken(t *testing.T, email string) string {
	t.Helper()
	conn, err := shareddb.Get(context.Background())
	require.NoError(t, err)
	defer conn.Release()
	var token string
	require.NoError(t, conn.QueryRow(context.Background(), "SELECT token FROM sealed_context WHERE kind = 'platform_invite' AND email = $1", email).Scan(&token))
	return token
}

var referralTables = []string{"customer", "organization", "membership", "platform_role", "platform_setting", "subscription", "payment",
	"billing_fake_decline", "referral", "referral_link", "entitlement_grant", "sealed_context", "shorturl"}

// referralConfig is the seeded formula (migration 0051) with overrides.
func referralConfig(over map[string]any) map[string]any {
	c := map[string]any{
		"maxReferrals": 10,
		"holdDays":     30,
		"rates":        map[string]any{"USD": map[string]int{"max_short_urls": 1000, "max_landing_pages": 50, "max_campaigns": 10}},
		"maxCounted":   map[string]int{"USD": 10000},
		"milestones":   map[string]int{"custom_keys": 3},
		"ceiling":      map[string]int{"max_short_urls": 20000, "max_landing_pages": 500, "max_campaigns": 100},
	}
	for k, v := range over {
		c[k] = v
	}
	return c
}

// enableReferrals turns the program on with the formula changed by over (and the settings in extra); the
// returned func restores the seeded formula (platform_setting is truncated by the test anyway).
func enableReferrals(t *testing.T, root string, over map[string]any, extra ...map[string]any) func() {
	t.Helper()
	set := map[string]any{"enabled": true}
	for _, e := range extra {
		for k, v := range e {
			set[k] = v
		}
	}
	status, body := do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(over), "settings": set})
	require.Equal(t, http.StatusOK, status, body)
	return func() {
		status, _ := do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(nil), "settings": map[string]any{"enabled": false, "maxValuePercent": 35}})
		assert.Equal(t, http.StatusOK, status)
	}
}

// buy checks out a plan for org with the fake provider and pays it (first payment) or applies it (upgrade).
func buy(t *testing.T, token, org string, plan int, period string) {
	t.Helper()
	status, co := do(t, http.MethodPost, "/billing/checkout", token, org, map[string]any{"plan": plan, "currency": "USD", "period": period})
	require.Equal(t, http.StatusOK, status, co)
	if co["status"] == "redirect" {
		status, paid := do(t, http.MethodPost, "/billing/fake/checkouts/"+co["paymentId"].(string)+"/pay", token, "", nil)
		require.Equal(t, http.StatusOK, status, paid)
		return
	}
	require.Contains(t, []any{"applied", "scheduled"}, co["status"])
}

func myReferrals(t *testing.T, token, org string) []map[string]any {
	t.Helper()
	status, list := doListOrg(t, http.MethodGet, "/referrals", token, org)
	require.Equal(t, http.StatusOK, status)
	return list
}

func limits(t *testing.T, token, org string) map[string]any {
	t.Helper()
	status, ent := do(t, http.MethodGet, "/organizations/"+org+"/entitlements", token, org, nil)
	require.Equal(t, http.StatusOK, status)
	return ent
}

func TestReferralLifecycle(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@ref.test")
		orgA := createOrg(t, alice, "Alice Co")

		// on by default
		status, terms := do(t, http.MethodGet, "/referral-bonus", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, terms["enabled"])

		// switched off: no customer actions
		status, _ = do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(nil), "settings": map[string]any{"enabled": false}})
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, terms = do(t, http.MethodGet, "/referral-bonus", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, terms["enabled"])

		defer enableReferrals(t, root, nil)()

		status, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		code := link["code"].(string)
		assert.Equal(t, orgA, link["bonusOrgId"])
		assert.Contains(t, link["url"], "/join?ref="+code)

		// Bob signs up through the link
		bob := login(t, "bob@bobmail.test")
		orgB := createOrg(t, bob, "Bob Co")
		status, cl := do(t, http.MethodPost, "/referrals/claim", bob, "", map[string]string{"ref": code})
		require.Equal(t, http.StatusOK, status, cl)
		require.NotNil(t, cl["referral"])
		assert.Equal(t, "signed_up", cl["referral"].(map[string]any)["status"])
		// one referral per invitee: a second claim does nothing
		status, cl = do(t, http.MethodPost, "/referrals/claim", bob, "", map[string]string{"ref": code})
		require.Equal(t, http.StatusOK, status)
		assert.Nil(t, cl["referral"])

		list := myReferrals(t, alice, orgA)
		require.Len(t, list, 1)
		assert.Equal(t, "b***@bobmail.test", list[0]["invitee"], "link invitees are masked")
		id := list[0]["id"].(string)

		// Bob pays $9/month for his own org → on hold
		buy(t, bob, orgB, 1, "month")
		list = myReferrals(t, alice, orgA)
		assert.Equal(t, "on_hold", list[0]["status"])
		assert.NotNil(t, list[0]["holdUntil"])
		assert.Equal(t, float64(25), limits(t, alice, orgA)["maxShortURLs"], "nothing during the hold")

		// end the hold (dev aid) → active: $9 → +90 links, +4 pages (floor 4.5), no campaign (0.9)
		status, r := do(t, http.MethodPost, "/admin/referrals/"+id+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status, r)
		assert.Equal(t, "active", r["status"])
		ent := limits(t, alice, orgA)
		assert.Equal(t, float64(25+90), ent["maxShortURLs"])
		assert.Equal(t, float64(3+4), ent["maxLandingPages"])
		assert.Equal(t, float64(1), ent["maxCampaigns"])
		assert.Equal(t, map[string]any{"maxShortURLs": float64(90), "maxLandingPages": float64(4)}, ent["bonus"])
		// billing never sees it: the plan catalog's Free plan is unchanged
		status, pl := do(t, http.MethodGet, "/plans/0", root, "", nil)
		if status == http.StatusOK {
			assert.Equal(t, float64(25), pl["maxShortURLs"])
		}

		// Bob upgrades to Pro ($29) → recomputed up: +290 links, +14 pages, +2 campaigns
		buy(t, bob, orgB, 2, "month")
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(25+290), ent["maxShortURLs"])
		assert.Equal(t, float64(3+14), ent["maxLandingPages"])
		assert.Equal(t, float64(1+2), ent["maxCampaigns"])

		// the bonus survives the referrer's plan change, and unlimited stays unlimited
		setPlan(t, orgA, 1)
		assert.Equal(t, float64(500+290), limits(t, alice, orgA)["maxShortURLs"])
		setPlan(t, orgA, 3)
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(-1), ent["maxShortURLs"])
		assert.Nil(t, ent["bonus"], "nothing added to unlimited")
		setPlan(t, orgA, 0)

		// Bob downgrades to Starter at renewal → recomputed down
		buy(t, bob, orgB, 1, "month") // scheduled
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+orgB, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])

		// Bob cancels; at the end of the period the bonus is paused
		status, _ = do(t, http.MethodPost, "/billing/subscription/cancel", bob, orgB, nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+orgB, root, "", nil)
		require.Equal(t, http.StatusOK, status)
		list = myReferrals(t, alice, orgA)
		assert.Equal(t, "suspended", list[0]["status"])
		assert.Equal(t, float64(25), limits(t, alice, orgA)["maxShortURLs"])

		// Bob pays again (yearly Pro: 288.84/12 = 24.07/month) → resumed, no new hold
		buy(t, bob, orgB, 2, "year")
		list = myReferrals(t, alice, orgA)
		assert.Equal(t, "active", list[0]["status"])
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(25+240), ent["maxShortURLs"])
		assert.Equal(t, float64(3+12), ent["maxLandingPages"])

		// superadmin view and revoke
		status, all := do(t, http.MethodGet, "/admin/referrals?q=bob", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), all["total"])
		status, _ = do(t, http.MethodGet, "/admin/referrals", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)
		status, r = do(t, http.MethodPost, "/admin/referrals/"+id+"/revoke", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "revoked", r["status"])
		assert.Equal(t, float64(25), limits(t, alice, orgA)["maxShortURLs"])
	})
}

func TestReferralCapAndMilestone(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		// a milestone at 1 referral is worth more than 25% of the minimum payment: raise the limit
		defer enableReferrals(t, root, map[string]any{"maxReferrals": 1, "milestones": map[string]int{"custom_keys": 1}}, map[string]any{"maxValuePercent": 50})()
		alice := login(t, "alice@cap.test")
		orgA := createOrg(t, alice, "Cap Co")
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		code := link["code"].(string)

		ids := []string{}
		orgs := []string{}
		tokens := []string{}
		for _, email := range []string{"one@cap2.test", "two@cap3.test"} {
			tok := login(t, email)
			org := createOrg(t, tok, email)
			status, cl := do(t, http.MethodPost, "/referrals/claim", tok, "", map[string]string{"ref": code})
			require.Equal(t, http.StatusOK, status)
			ids = append(ids, cl["referral"].(map[string]any)["id"].(string))
			buy(t, tok, org, 1, "month")
			orgs, tokens = append(orgs, org), append(tokens, tok)
		}
		for _, id := range ids {
			status, _ := do(t, http.MethodPost, "/admin/referrals/"+id+"/release-hold", root, "", nil)
			require.Equal(t, http.StatusOK, status)
		}
		byID := map[string]string{}
		for _, r := range myReferrals(t, alice, orgA) {
			byID[r["id"].(string)] = r["status"].(string)
		}
		assert.Equal(t, "active", byID[ids[0]])
		assert.Equal(t, "waiting", byID[ids[1]], "the cap is 1")
		ent := limits(t, alice, orgA)
		assert.Equal(t, float64(25+90), ent["maxShortURLs"])
		assert.Equal(t, true, ent["customKeys"], "milestone at 1 active referral")
		assert.Equal(t, []any{"customKeys"}, ent["bonusFlags"])

		// the first stops paying → its slot goes to the waiting one
		status, _ := do(t, http.MethodPost, "/billing/subscription/cancel", tokens[0], orgs[0], nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+orgs[0], root, "", nil)
		require.Equal(t, http.StatusOK, status)
		for _, r := range myReferrals(t, alice, orgA) {
			byID[r["id"].(string)] = r["status"].(string)
		}
		assert.Equal(t, "suspended", byID[ids[0]])
		assert.Equal(t, "active", byID[ids[1]])
		assert.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])
	})
}

// Per-referral steps (+1 API token for every 2 active referrals) and the step bonus (+50 % on the rate-based
// bonus for every 2) follow the count of active referrals: granted at activation, gone when one stops paying.
func TestReferralStepsAndStepBonus(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, map[string]any{"maxReferrals": 2, "milestones": map[string]int{},
			"perReferrals": map[string]int{"max_api_tokens": 2}, "stepBonus": map[string]int{"every": 2, "percent": 50}},
			map[string]any{"maxValuePercent": 100})()
		alice := login(t, "alice@steps.test")
		orgA := createOrg(t, alice, "Steps Co")
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		code := link["code"].(string)

		status, terms := do(t, http.MethodGet, "/referral-bonus", alice, orgA, nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, map[string]any{"maxApiTokens": float64(2)}, terms["perReferrals"])
		assert.Equal(t, map[string]any{"every": float64(2), "percent": float64(50), "maxSteps": float64(0)}, terms["stepBonus"])

		ids, orgs, tokens := []string{}, []string{}, []string{}
		for _, email := range []string{"one@steps2.test", "two@steps3.test"} {
			tok := login(t, email)
			org := createOrg(t, tok, email)
			status, cl := do(t, http.MethodPost, "/referrals/claim", tok, "", map[string]string{"ref": code})
			require.Equal(t, http.StatusOK, status)
			ids = append(ids, cl["referral"].(map[string]any)["id"].(string))
			buy(t, tok, org, 1, "month")
			orgs, tokens = append(orgs, org), append(tokens, tok)
		}
		// one active referral: its own bonus only
		status, _ = do(t, http.MethodPost, "/admin/referrals/"+ids[0]+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		ent := limits(t, alice, orgA)
		assert.Equal(t, float64(25+90), ent["maxShortURLs"])
		assert.Equal(t, float64(0), ent["maxApiTokens"])

		// two: +1 API token, and +50 % on the 180 links the two earn
		status, _ = do(t, http.MethodPost, "/admin/referrals/"+ids[1]+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(25+180+90), ent["maxShortURLs"])
		assert.Equal(t, float64(1), ent["maxApiTokens"])
		_, terms = do(t, http.MethodGet, "/referral-bonus", alice, orgA, nil)
		assert.Equal(t, float64(50), terms["boostPercent"])
		assert.Equal(t, float64(270), terms["bonus"].(map[string]any)["maxShortURLs"])
		assert.Equal(t, float64(1), terms["bonus"].(map[string]any)["maxApiTokens"])

		// the first stops paying → back under the step: the token and the step bonus end
		status, _ = do(t, http.MethodPost, "/billing/subscription/cancel", tokens[0], orgs[0], nil)
		require.Equal(t, http.StatusOK, status)
		status, _ = do(t, http.MethodPost, "/billing/fake/renew/"+orgs[0], root, "", nil)
		require.Equal(t, http.StatusOK, status)
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(25+90), ent["maxShortURLs"])
		assert.Equal(t, float64(0), ent["maxApiTokens"])

		// a revoke works the same way: nothing left
		status, _ = do(t, http.MethodPost, "/admin/referrals/"+ids[1]+"/revoke", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(25), limits(t, alice, orgA)["maxShortURLs"])
	})
}

func TestReferralAbuseChecks(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, nil)()
		john := login(t, "John.Smith@gmail.com")
		orgJ := createOrg(t, john, "John Co")

		// an invitation to his own address, +tagged on googlemail → self
		status, _ := do(t, http.MethodPost, "/referrals", john, orgJ, map[string]string{"email": "johnsmith+2@gmail.com"})
		assert.Equal(t, http.StatusBadRequest, status, "that's your own address (normalized)")
		status, inv := do(t, http.MethodPost, "/referrals", john, orgJ, map[string]string{"email": "jo.hn.smith+x@googlemail.com"})
		assert.Equal(t, http.StatusBadRequest, status, inv)

		// via the link, a +tag account of his own → not eligible: self
		_, link := do(t, http.MethodGet, "/me/referral-link", john, orgJ, nil)
		code := link["code"].(string)
		alt := login(t, "johnsmith+alt@googlemail.com")
		status, cl := do(t, http.MethodPost, "/referrals/claim", alt, "", map[string]string{"ref": code})
		require.Equal(t, http.StatusOK, status)
		r := cl["referral"].(map[string]any)
		assert.Equal(t, "not_eligible", r["status"])
		assert.Equal(t, "self", r["reason"])

		// an existing account's +alias → existing_account
		_ = login(t, "dana@mail.test")
		alias := login(t, "dana+new@mail.test")
		status, cl = do(t, http.MethodPost, "/referrals/claim", alias, "", map[string]string{"ref": code})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "existing_account", cl["referral"].(map[string]any)["reason"])

		// a disposable domain
		trash := login(t, "x@mailinator.com")
		_, cl = do(t, http.MethodPost, "/referrals/claim", trash, "", map[string]string{"ref": code})
		assert.Equal(t, "disposable", cl["referral"].(map[string]any)["reason"])

		// an email invitation: accepted by the invitee, a second one to the same person is refused
		status, inv = do(t, http.MethodPost, "/referrals", john, orgJ, map[string]string{"email": "Kate@Corp.test"})
		require.Equal(t, http.StatusCreated, status, inv)
		status, _ = do(t, http.MethodPost, "/referrals", john, orgJ, map[string]string{"email": "kate+1@corp.test"})
		assert.Equal(t, http.StatusConflict, status, "invited recently (normalized)")
		list := myReferrals(t, john, orgJ)
		for _, x := range list {
			if x["invitee"] == "Kate@Corp.test" {
				assert.Equal(t, "invited", x["status"])
			}
		}
		// the invitation token is only in the email; read it from the sealed context
		token := sealedToken(t, "Kate@Corp.test")
		status, info := do(t, http.MethodGet, "/referral-invites/"+token, "", "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "Kate@Corp.test", info["email"])
		kate := login(t, "kate@corp.test")
		status, cl = do(t, http.MethodPost, "/referrals/claim", kate, "", map[string]string{"invite": token, "ref": code})
		require.Equal(t, http.StatusOK, status, cl)
		assert.Equal(t, "signed_up", cl["referral"].(map[string]any)["status"])

		status, all := do(t, http.MethodGet, "/admin/referrals", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(4), all["total"])
	})
}

func TestReferralConfigEditorAndGrants(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		alice := login(t, "alice@grant.test")
		orgA := createOrg(t, alice, "Grant Co")

		status, ev := do(t, http.MethodGet, "/admin/referral-bonus", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, true, ev["ok"])
		status, _ = do(t, http.MethodGet, "/admin/referral-bonus", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		// worth more than 25% of the payment → refused, with the evaluation
		greedy := referralConfig(map[string]any{"rates": map[string]any{"USD": map[string]int{"max_short_urls": 5000}}})
		status, ev = do(t, http.MethodPost, "/admin/referral-bonus/check", root, "", map[string]any{"config": greedy})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, false, ev["ok"])
		status, ev = do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": greedy})
		assert.Equal(t, http.StatusBadRequest, status)
		assert.NotNil(t, ev["evaluation"])
		// …unless the limit is raised
		status, _ = do(t, http.MethodPost, "/admin/referral-bonus/check", root, "", map[string]any{"config": greedy, "settings": map[string]any{"maxValuePercent": 50}})
		require.Equal(t, http.StatusOK, status)

		// superadmin comps add to the plan and survive a plan change
		status, g := do(t, http.MethodPost, "/organizations/"+orgA+"/grants", root, "", map[string]any{"feature": "max_short_urls", "delta": 100, "note": "beta"})
		require.Equal(t, http.StatusCreated, status, g)
		status, _ = do(t, http.MethodPost, "/organizations/"+orgA+"/grants", root, "", map[string]any{"feature": "linkPasswords"})
		require.Equal(t, http.StatusCreated, status)
		status, _ = do(t, http.MethodPost, "/organizations/"+orgA+"/grants", alice, "", map[string]any{"feature": "max_short_urls", "delta": 100})
		assert.Equal(t, http.StatusForbidden, status)
		ent := limits(t, alice, orgA)
		assert.Equal(t, float64(125), ent["maxShortURLs"])
		assert.Equal(t, true, ent["linkPasswords"])
		setPlan(t, orgA, 1)
		assert.Equal(t, float64(600), limits(t, alice, orgA)["maxShortURLs"])
		setPlan(t, orgA, 0)
		status, _ = do(t, http.MethodDelete, "/organizations/"+orgA+"/grants/"+g["id"].(string), root, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		assert.Equal(t, float64(25), limits(t, alice, orgA)["maxShortURLs"])
		status, gs := doList(t, http.MethodGet, "/organizations/"+orgA+"/grants", root)
		require.Equal(t, http.StatusOK, status)
		assert.Len(t, gs, 2)
	})
}

// A saved formula reaches organizations at their next referral event — or at once with the re-sync: the
// rate-based bonus is recomputed from the current payment and the steps follow; a second run changes nothing.
func TestReferralResync(t *testing.T) {
	testdb.WithTables(t, referralTables, func() {
		root := login(t, "root@test.io")
		defer enableReferrals(t, root, nil, map[string]any{"maxValuePercent": 100})()
		alice := login(t, "alice@resync.test")
		orgA := createOrg(t, alice, "Resync Co")
		_, link := do(t, http.MethodGet, "/me/referral-link", alice, orgA, nil)
		bob := login(t, "bob@resync2.test")
		orgB := createOrg(t, bob, "Bob Co")
		status, cl := do(t, http.MethodPost, "/referrals/claim", bob, "", map[string]string{"ref": link["code"].(string)})
		require.Equal(t, http.StatusOK, status)
		buy(t, bob, orgB, 1, "month")
		status, _ = do(t, http.MethodPost, "/admin/referrals/"+cl["referral"].(map[string]any)["id"].(string)+"/release-hold", root, "", nil)
		require.Equal(t, http.StatusOK, status)
		ent := limits(t, alice, orgA)
		require.Equal(t, float64(25+90), ent["maxShortURLs"])
		require.Equal(t, float64(0), ent["maxApiTokens"])

		// only a superadmin may re-sync
		status, _ = do(t, http.MethodPost, "/admin/referrals/resync", alice, "", nil)
		assert.Equal(t, http.StatusForbidden, status)

		// nothing changed yet: a re-sync looks at alice's organization and changes nothing
		status, res := do(t, http.MethodPost, "/admin/referrals/resync", root, "", nil)
		require.Equal(t, http.StatusOK, status, res)
		assert.Equal(t, map[string]any{"organizations": float64(1), "changed": float64(0), "failed": float64(0)}, res)

		// a new formula: double rates, +1 API token per active referral — organizations keep the old grants
		status, body := do(t, http.MethodPut, "/admin/referral-bonus", root, "", map[string]any{"config": referralConfig(map[string]any{
			"rates":        map[string]any{"USD": map[string]int{"max_short_urls": 2000, "max_landing_pages": 50, "max_campaigns": 10}},
			"perReferrals": map[string]int{"max_api_tokens": 1}})})
		require.Equal(t, http.StatusOK, status, body)
		assert.Equal(t, float64(25+90), limits(t, alice, orgA)["maxShortURLs"])

		status, res = do(t, http.MethodPost, "/admin/referrals/resync", root, "", nil)
		require.Equal(t, http.StatusOK, status, res)
		assert.Equal(t, map[string]any{"organizations": float64(1), "changed": float64(1), "failed": float64(0)}, res)
		ent = limits(t, alice, orgA)
		assert.Equal(t, float64(25+180), ent["maxShortURLs"])
		assert.Equal(t, float64(1), ent["maxApiTokens"])

		// idempotent
		status, res = do(t, http.MethodPost, "/admin/referrals/resync", root, "", nil)
		require.Equal(t, http.StatusOK, status, res)
		assert.Equal(t, float64(0), res["changed"])
		assert.Equal(t, float64(25+180), limits(t, alice, orgA)["maxShortURLs"])
	})
}
