package referral

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	testdb "github.com/lnk.by/shared/test/db"
)

func orgText(t *testing.T, o uuid.UUID, col string) *string {
	t.Helper()
	ctx := context.Background()
	conn, err := shareddb.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	var v *string
	require.NoError(t, conn.QueryRow(ctx, "SELECT "+col+" FROM organization WHERE id = $1", o).Scan(&v))
	return v
}

// The superadmin's contest tools: the published rules, the live standings, closing the running period
// early, revoking one prize.
func TestContestAdminTools(t *testing.T) {
	ctx := context.Background()
	defer func() {
		b, _ := json.Marshal(DefaultConfig())
		mustExec(t, "UPDATE referral_config SET config = $1 WHERE id = 'default'", b)
	}()
	testdb.WithTables(t, contestTables, func() {
		// a fixed running period: November 2026, looked at on the 20th
		now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
		start, _ := PeriodBounds(PeriodMonth, now)
		org(t, orgA, "Alpha", "IL", "a@alpha.test")
		org(t, orgB, "Beta", "IL", "b@beta.test")
		friends(t, orgA, 4, start.Add(time.Hour), "IL", "IL")
		friends(t, orgB, 3, start.Add(2*time.Hour), "IL", "IL")
		friends(t, orgB, 2, now.Add(time.Hour), "IL", "IL") // after "now": not counted yet

		// contests off
		rules, err := ContestRulesFor(ctx)
		require.NoError(t, err)
		assert.False(t, rules.Enabled)
		assert.ErrorIs(t, CloseNow(ctx, PeriodMonth, now), service.ErrConflict)
		assert.ErrorIs(t, CloseNow(ctx, "week", now), service.ErrValidation)

		cc := DefaultContestConfig()
		cc.Enabled = true
		since := start.AddDate(0, -1, 0)
		cc.Since = &since
		saveContests(t, cc)

		rules, err = ContestRulesFor(ctx)
		require.NoError(t, err)
		assert.True(t, rules.Enabled)
		require.Len(t, rules.Periods, 2)
		assert.Equal(t, PeriodView{Period: PeriodMonth, Winners: 1, Multipliers: []float64{2}, MinQualified: 3}, rules.Periods[0])
		assert.Equal(t, PeriodYear, rules.Periods[1].Period)
		require.NotNil(t, rules.StartsAt)
		assert.True(t, rules.ReawardOnRevocation)

		// live standings of the running month
		_, err = AdminStandingsFor(ctx, "week", now)
		assert.ErrorIs(t, err, service.ErrValidation)
		st, err := AdminStandingsFor(ctx, "", now)
		require.NoError(t, err)
		assert.Equal(t, PeriodMonth, st.Period)
		assert.Equal(t, start, st.StartsAt)
		require.Len(t, st.Entries, 2)
		assert.Equal(t, orgA, st.Entries[0].OrgID)
		assert.Equal(t, 4, st.Entries[0].Qualified)
		assert.Equal(t, 1, st.Entries[0].Rank)
		assert.Equal(t, "Alpha", st.Entries[0].OrgName)
		assert.Equal(t, 3, st.Entries[1].Qualified, "friends confirmed after now don't count")

		// close the running month early: once
		require.NoError(t, CloseNow(ctx, PeriodMonth, now))
		assert.ErrorIs(t, CloseNow(ctx, PeriodMonth, now), service.ErrConflict, "already closed")
		k := contestID(t, PeriodMonth, start, ScopeOverall, "")
		ea := entry(t, k, orgA)
		require.NotNil(t, ea)
		assert.Equal(t, 1, ea.Rank)
		assert.Equal(t, 4, ea.Q)
		require.NotNil(t, ea.Status)
		assert.Equal(t, PrizePending, *ea.Status)

		// revoke the winner's prize; only once, only where there is one
		require.NoError(t, RevokePrize(ctx, k, orgA, now))
		assert.Equal(t, PrizeRevoked, *entry(t, k, orgA).Status)
		assert.ErrorIs(t, RevokePrize(ctx, k, orgA, now), service.ErrConflict)
		assert.ErrorIs(t, RevokePrize(ctx, k, orgB, now), service.ErrConflict, "no prize to revoke")
		assert.Error(t, RevokePrize(ctx, uuid.Must(uuid.NewV4()), orgA, now), "no such contest")
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_prize_revoked'"))
	})
}

// How an organization may be announced: validation of the nickname, the person's name and the choice.
func TestSetConsent(t *testing.T) {
	ctx := context.Background()
	testdb.WithTables(t, contestTables, func() {
		org(t, orgA, "Alpha", "IL", "a@alpha.test")
		admin := adminOf(t, orgA)

		assert.ErrorIs(t, SetConsent(ctx, uuid.Must(uuid.NewV4()), admin, ConsentInput{Announce: strp(AnnounceAnonymous)}), service.ErrNotFound)
		bad := map[string]ConsentInput{
			"nickname too long":    {DisplayName: strp(strings.Repeat("n", 41))},
			"nickname is an email": {DisplayName: strp("me@alpha.test")},
			"unknown choice":       {Announce: strp("loudly")},
			"nickname not given":   {Announce: strp(AnnounceNickname)},
			"nickname cleared":     {Announce: strp(AnnounceNickname), DisplayName: strp("  ")},
		}
		for name, in := range bad {
			assert.ErrorIs(t, SetConsent(ctx, orgA, admin, in), service.ErrValidation, name)
		}

		// a 40-character nickname (counted in characters, not bytes) and announcing by it
		nick := strings.Repeat("ש", 40)
		require.NoError(t, SetConsent(ctx, orgA, admin, ConsentInput{Announce: strp(AnnounceNickname), DisplayName: strp("  " + nick + " ")}))
		assert.Equal(t, nick, *orgText(t, orgA, "contest_display_name"))
		assert.Equal(t, AnnounceNickname, *orgText(t, orgA, "contest_announce"))

		// the person: the answering admin's name is captured
		require.NoError(t, SetConsent(ctx, orgA, admin, ConsentInput{Announce: strp(AnnouncePerson)}))
		assert.Equal(t, "Alpha Admin", *orgText(t, orgA, "contest_person_name"))
		assert.Equal(t, nick, *orgText(t, orgA, "contest_display_name"), "the nickname is kept")
		// switching to the organization forgets the person's name
		require.NoError(t, SetConsent(ctx, orgA, admin, ConsentInput{Announce: strp(AnnounceOrganization)}))
		assert.Nil(t, orgText(t, orgA, "contest_person_name"))

		// an admin whose name is an email address can't be announced by it
		mustExec(t, "UPDATE customer SET name = 'a@alpha.test' WHERE id = $1", admin)
		assert.ErrorIs(t, SetConsent(ctx, orgA, admin, ConsentInput{Announce: strp(AnnouncePerson)}), service.ErrValidation)
		assert.Equal(t, 3, testdb.ScanInt(t, "SELECT count(*) FROM audit_log WHERE action = 'referral.contest_consent'"))
	})
}
