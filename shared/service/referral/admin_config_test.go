package referral

import (
	"context"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/settings"
	testdb "github.com/lnk.by/shared/test/db"
)

func ip(v int) *int { return &v }

// Superadmin comps: validation, the JSON name accepted for a feature, flags, listing and ending.
func TestSuperadminGrants(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, []string{"organization", "entitlement_grant", "audit_log"}, func() {
		now := time.Now().UTC()
		o := uuid.Must(uuid.NewV4())
		mustExec(t, "INSERT INTO organization (id, name, status) VALUES ($1, 'Org', 'active')", o)
		base, err := entitlement.ForOrg(ctx, o)
		require.NoError(t, err)

		bad := map[string]GrantInput{
			"unknown feature":        {Feature: "stats_level", Delta: ip(1)},
			"flag given a delta":     {Feature: "custom_keys", Delta: ip(1)},
			"no delta":               {Feature: "max_seats"},
			"zero delta":             {Feature: "max_seats", Delta: ip(0)},
			"delta and flag":         {Feature: "max_seats", Delta: ip(1), Flag: boolp(true)},
			"validUntil in the past": {Feature: "max_seats", Delta: ip(1), ValidUntil: &now},
		}
		for name, in := range bad {
			_, err := AddGrant(ctx, o, in, uuid.Nil, now)
			assert.ErrorIs(t, err, service.ErrValidation, name)
		}
		_, err = AddGrant(ctx, uuid.Must(uuid.NewV4()), GrantInput{Feature: "max_seats", Delta: ip(1)}, uuid.Nil, now)
		assert.ErrorIs(t, err, service.ErrNotFound, "unknown organization")

		until := now.Add(48 * time.Hour)
		seats, err := AddGrant(ctx, o, GrantInput{Feature: "maxSeats", Delta: ip(3), ValidUntil: &until, Note: "  sales deal  "}, uuid.Nil, now)
		require.NoError(t, err)
		assert.Equal(t, "max_seats", seats.Feature, "the JSON name is accepted and stored as the column")
		assert.Equal(t, "maxSeats", seats.Field)
		assert.Equal(t, "superadmin", seats.SourceKind)
		require.NotNil(t, seats.Note)
		assert.Equal(t, "sales deal", *seats.Note)
		keys, err := AddGrant(ctx, o, GrantInput{Feature: "custom_keys"}, uuid.Nil, now)
		require.NoError(t, err)
		require.NotNil(t, keys.Flag)
		assert.True(t, *keys.Flag, "an on/off feature is granted on")
		assert.Nil(t, keys.Delta)

		ent, err := entitlement.ForOrg(ctx, o)
		require.NoError(t, err)
		assert.Equal(t, base.MaxSeats+3, ent.MaxSeats)
		assert.True(t, ent.CustomKeys)

		// a referral grant can't be ended here
		ref := uuid.Must(uuid.NewV4())
		mustExec(t, "INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status) VALUES ($1, $2, 'max_short_urls', 5, 'referral_step', 'active')", ref, o)
		assert.ErrorIs(t, EndGrant(ctx, o, ref), service.ErrConflict)
		assert.ErrorIs(t, EndGrant(ctx, uuid.Must(uuid.NewV4()), seats.ID), service.ErrNotFound, "another organization's grant")

		require.NoError(t, EndGrant(ctx, o, seats.ID))
		require.NoError(t, EndGrant(ctx, o, seats.ID), "ending twice is a no-op")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'grant.ended'"))
		ent, err = entitlement.ForOrg(ctx, o)
		require.NoError(t, err)
		assert.Equal(t, base.MaxSeats, ent.MaxSeats)

		// active grants first, then newest
		list, err := ListGrants(ctx, o)
		require.NoError(t, err)
		require.Len(t, list, 3)
		assert.Equal(t, "active", list[0].Status)
		assert.Equal(t, "active", list[1].Status)
		assert.Equal(t, "ended", list[2].Status)
		assert.Equal(t, seats.ID, list[2].ID)

		// the job ends a comp whose time is up
		expired := uuid.Must(uuid.NewV4())
		mustExec(t, `INSERT INTO entitlement_grant (id, org_id, feature, delta, source_kind, status, valid_until)
			VALUES ($1, $2, 'max_routers', 1, 'superadmin', 'active', $3)`, expired, o, now.Add(-time.Minute))
		_, err = RunDue(ctx, now)
		require.NoError(t, err)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM entitlement_grant WHERE id = $1 AND status = 'ended'", expired))
	})
}

func TestConfigValidate(t *testing.T) {
	ok := DefaultConfig()
	ok.normalize()
	require.NoError(t, ok.validate())

	bad := map[string]func(c *Config){
		"negative cap":             func(c *Config) { c.MaxReferrals = -1 },
		"cap too high":             func(c *Config) { c.MaxReferrals = 1001 },
		"hold too long":            func(c *Config) { c.HoldDays = 366 },
		"lower-case currency":      func(c *Config) { c.Rates["usd"] = map[string]int{"max_short_urls": 1} },
		"not a currency":           func(c *Config) { c.Rates["US"] = map[string]int{"max_short_urls": 1} },
		"rate of a flag":           func(c *Config) { c.Rates["USD"]["custom_keys"] = 1 },
		"negative rate":            func(c *Config) { c.Rates["USD"]["max_short_urls"] = -1 },
		"rate too high":            func(c *Config) { c.Rates["USD"]["max_short_urls"] = 10_000_001 },
		"maxCounted currency":      func(c *Config) { c.MaxCounted["eur"] = 1 },
		"negative maxCounted":      func(c *Config) { c.MaxCounted["USD"] = -1 },
		"milestone of a number":    func(c *Config) { c.Milestones["max_seats"] = 1 },
		"negative milestone":       func(c *Config) { c.Milestones["custom_keys"] = -1 },
		"step of a flag":           func(c *Config) { c.PerReferrals["custom_qr"] = 1 },
		"step too rare":            func(c *Config) { c.PerReferrals["max_seats"] = 1001 },
		"units of a flag":          func(c *Config) { c.PerReferralUnits["qr_stats"] = 2 },
		"units too many":           func(c *Config) { c.PerReferralUnits["max_seats"] = 100_001 },
		"step bonus every":         func(c *Config) { c.StepBonus.Every = 1001 },
		"step bonus percent":       func(c *Config) { c.StepBonus.Percent = -1 },
		"step bonus max steps":     func(c *Config) { c.StepBonus.MaxSteps = 101 },
		"ceiling of a flag":        func(c *Config) { c.Ceiling["custom_keys"] = 1 },
		"negative ceiling":         func(c *Config) { c.Ceiling["max_seats"] = -1 },
		"contest multiplier below": func(c *Config) { cc := DefaultContestConfig(); cc.MaxMultiplier = 0.5; c.Contests = &cc },
	}
	for name, breakIt := range bad {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.normalize()
			breakIt(&c)
			assert.ErrorIs(t, c.validate(), service.ErrValidation)
		})
	}
	// the documented bounds themselves are fine
	c := DefaultConfig()
	c.normalize()
	c.MaxReferrals, c.HoldDays = 1000, 365
	c.StepBonus = StepBonus{Every: 1000, Percent: 1000, MaxSteps: 100}
	assert.NoError(t, c.validate())
}

func TestMoneyListAndSettingsInput(t *testing.T) {
	assert.Equal(t, "EUR:800,USD:900", moneyList(map[string]int64{"usd": 900, "EUR": 800}), "sorted, upper-cased")
	assert.Equal(t, "", moneyList(nil))

	s := Settings{Enabled: true, MinPayment: map[string]int64{"USD": 900}, MaxValuePercent: 35}
	var none *SettingsInput
	assert.Equal(t, s, none.apply(s), "nil input changes nothing")
	assert.Equal(t, s, (&SettingsInput{}).apply(s), "empty input changes nothing")
	off, pct := false, 50
	got := (&SettingsInput{Enabled: &off, MinPayment: map[string]int64{"eur": 700}, MaxValuePercent: &pct}).apply(s)
	assert.False(t, got.Enabled)
	assert.Equal(t, map[string]int64{"EUR": 700}, got.MinPayment, "the list is replaced, codes upper-cased")
	assert.Equal(t, 50, got.MaxValuePercent)
	assert.Equal(t, map[string]int64{"USD": 900}, s.MinPayment, "the input settings are not modified")
}

// SaveConfig and SaveAll: validation, the value check, the stored formula and settings, audit.
func TestSaveConfigAndSaveAll(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, []string{"platform_setting", "audit_log"}, func() {
		defer mustExec(t, "UPDATE referral_config SET config = $1, updated_by = NULL WHERE id = 'default'", mustJSON(t, DefaultConfig()))
		by := uuid.Must(uuid.NewV4())

		c := DefaultConfig()
		c.MaxReferrals = -5
		_, err := SaveConfig(ctx, c, by)
		assert.ErrorIs(t, err, service.ErrValidation)

		// worth more than 35 % of the payment: refused with the evaluation, nothing saved
		c = DefaultConfig()
		c.Rates["USD"]["max_short_urls"] = 5000
		ev, err := SaveConfig(ctx, c, by)
		assert.ErrorIs(t, err, service.ErrValidation)
		assert.False(t, ev.OK)
		stored, err := GetConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, DefaultConfig(), stored)

		c = DefaultConfig()
		c.MaxReferrals, c.HoldDays = 8, 14
		ev, err = SaveConfig(ctx, c, by)
		require.NoError(t, err)
		assert.True(t, ev.OK)
		stored, err = GetConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, 8, stored.MaxReferrals)
		assert.Equal(t, 14, stored.HoldDays)
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM referral_config WHERE id = 'default' AND updated_by = $1", by))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral_bonus.updated'"))

		// switching contests on needs the rules confirmation; then since and the reviewer are recorded (a
		// formula with only the links rate leaves room under the value limit for the 2× prize)
		c.Rates["USD"] = map[string]int{"max_short_urls": 1000}
		cc := DefaultContestConfig()
		cc.Enabled = true
		c.Contests = &cc
		_, err = SaveConfig(ctx, c, by)
		assert.ErrorIs(t, err, service.ErrValidation)
		cc.ConfirmRulesReviewed = true
		_, err = SaveConfig(ctx, c, by)
		require.NoError(t, err)
		stored, err = GetConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, stored.Contests)
		assert.NotNil(t, stored.Contests.Since)
		require.NotNil(t, stored.Contests.RulesReviewedBy)
		assert.Equal(t, by, *stored.Contests.RulesReviewedBy)
		assert.False(t, stored.Contests.ConfirmRulesReviewed, "input only, never stored")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_rules_reviewed'"))

		// SaveAll: bad settings are refused before anything is written
		off, tooMuch, pct := false, 101, 40
		_, err = SaveAll(ctx, DefaultConfig(), &SettingsInput{Enabled: &off, MaxValuePercent: &tooMuch}, uuid.Nil)
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = SaveAll(ctx, DefaultConfig(), &SettingsInput{Enabled: &off, MinPayment: map[string]int64{"US": 900}}, uuid.Nil)
		assert.ErrorIs(t, err, service.ErrValidation)
		_, err = SaveAll(ctx, DefaultConfig(), &SettingsInput{Enabled: &off, MinPayment: map[string]int64{"USD": -1}}, uuid.Nil)
		assert.ErrorIs(t, err, service.ErrValidation)
		bad := DefaultConfig()
		bad.HoldDays = -1
		_, err = SaveAll(ctx, bad, &SettingsInput{Enabled: &off}, uuid.Nil)
		assert.ErrorIs(t, err, service.ErrValidation)
		// a lower value limit makes the default formula fail its value check: nothing is saved
		low := 10
		_, err = SaveAll(ctx, DefaultConfig(), &SettingsInput{Enabled: &off, MaxValuePercent: &low}, uuid.Nil)
		assert.ErrorIs(t, err, service.ErrValidation)
		assert.True(t, GetSettings(ctx).Enabled, "nothing was written")
		assert.Equal(t, 0, testdb.ScanInt(t, "SELECT count(*) FROM platform_setting"))

		ev, err = SaveAll(ctx, DefaultConfig(), &SettingsInput{Enabled: &off, MinPayment: map[string]int64{"usd": 1000}, MaxValuePercent: &pct}, uuid.Nil)
		require.NoError(t, err)
		assert.True(t, ev.OK)
		s := GetSettings(ctx)
		assert.False(t, s.Enabled)
		assert.Equal(t, map[string]int64{"USD": 1000}, s.MinPayment)
		assert.Equal(t, 40, s.MaxValuePercent)
		assert.Equal(t, "USD:1000", settings.Value(ctx, settings.KeyReferralMinPayment))
		assert.Equal(t, "off", settings.Value(ctx, settings.KeyReferralEnabled))
		stored, err = GetConfig(ctx)
		require.NoError(t, err)
		assert.Nil(t, stored.Contests, "the formula saved as given")

		// the live check doesn't save
		pct = 30
		ev, err = CheckConfig(ctx, DefaultConfig(), &SettingsInput{MaxValuePercent: &pct})
		require.NoError(t, err)
		assert.False(t, ev.OK)
		assert.Equal(t, 40, GetSettings(ctx).MaxValuePercent)
	})
}

func TestEmailDomains(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, "acme.test", domainOf("a@acme.test"))
	assert.Equal(t, "host.com", domainOf("weird@name@host.com"), "the last @ splits")
	assert.Equal(t, "", domainOf("no-at-sign"))

	testdb.WithTable(t, "platform_setting", func() {
		assert.True(t, isFreeMail(ctx, "gmail.com"))
		assert.False(t, isFreeMail(ctx, "corp.example"))
		assert.True(t, isDisposable(ctx, "mailinator.com"))
		assert.False(t, isDisposable(ctx, "throwaway.example"))

		mustExec(t, "INSERT INTO platform_setting (key, value) VALUES ($1, ' Corp.Example , other.example'), ($2, 'throwaway.example')",
			settings.KeyReferralExtraFreeMail, settings.KeyReferralExtraDisposable)
		assert.True(t, isFreeMail(ctx, "corp.example"), "extra free-mail domains, trimmed and lower-cased")
		assert.True(t, isFreeMail(ctx, "other.example"))
		assert.False(t, isFreeMail(ctx, "acme.test"))
		assert.True(t, isDisposable(ctx, "throwaway.example"))
		assert.False(t, isDisposable(ctx, "gmail.com"))
	})
}

func TestNoticeText(t *testing.T) {
	hold := time.Date(2027, 1, 30, 10, 0, 0, 0, time.UTC)
	invite := &Referral{Source: "invite", Invitee: "friend@x.test", HoldUntil: &hold, Bonus: map[string]int{"maxShortURLs": 90}}
	link := &Referral{Source: "link", Invitee: "f***@x.test", Bonus: map[string]int{}}

	subject, body := noticeText("signed_up", invite)
	assert.Equal(t, "Your friend joined lnk.by", subject)
	assert.Contains(t, body, "friend@x.test", "an invite names the address the referrer typed")
	_, body = noticeText("signed_up", link)
	assert.NotContains(t, body, "f***", "a link invitee is never named")
	assert.Contains(t, body, "Your friend")

	_, body = noticeText("on_hold", invite)
	assert.Contains(t, body, "on 2027-01-30")
	_, body = noticeText("on_hold", link)
	assert.NotContains(t, body, " on 2")

	_, body = noticeText("active", invite)
	assert.Contains(t, body, "+90 maxShortURLs")

	for _, n := range []string{"waiting", "suspended", "revoked", "ended", "not_eligible"} {
		subject, body := noticeText(n, invite)
		assert.NotEmpty(t, subject, n)
		assert.NotEmpty(t, body, n)
	}
	subject, body = noticeText("something_else", invite)
	assert.Empty(t, subject)
	assert.Empty(t, body)
}
