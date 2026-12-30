package shorturl

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	sdb "github.com/lnk.by/shared/db"
	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/blocked"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tables touched by CreateShortURL: the shorturl row plus one row per counter.
var statsTables = []string{"shorturl", "click_event"}

func TestMain(m *testing.M) {
	os.Exit(
		func() int {
			stop := db.Start(context.Background())
			defer stop()

			return m.Run()
		}(),
	)
}

// ---- pure logic (no DB) ----

func TestValidate(t *testing.T) {
	// target required
	assert.Error(t, (&ShortURL{}).Validate())

	// generated key: custom flag stays false
	gen := &ShortURL{Target: "http://example.com"}
	require.NoError(t, gen.Validate())
	assert.False(t, gen.custom)

	// a provided key marks it custom
	custom := &ShortURL{Target: "http://example.com", Key: "mykey"}
	require.NoError(t, custom.Validate())
	assert.True(t, custom.custom)

	// a negative click limit is refused; 0 means none
	assert.Error(t, (&ShortURL{Target: "http://example.com", DailyLimit: -1}).Validate())
	none := &ShortURL{Target: "http://example.com"}
	require.NoError(t, none.Validate())
	assert.Equal(t, []int{math.MaxInt32, math.MaxInt32, math.MaxInt32}, []int{none.TotalLimit, none.DailyLimit, none.HourlyLimit})
}

func TestGenerate(t *testing.T) {
	// not custom -> a key is generated and status defaults to active
	gen := &ShortURL{Target: "http://example.com"}
	require.NoError(t, gen.Validate())
	gen.Generate()
	assert.NotEmpty(t, gen.Key)
	assert.Equal(t, utils.StatusActive, gen.Status)

	// custom -> the provided key is kept
	custom := &ShortURL{Target: "http://example.com", Key: "keepme"}
	require.NoError(t, custom.Validate())
	custom.Generate()
	assert.Equal(t, "keepme", custom.Key)

	// a non-empty status is preserved
	preset := &ShortURL{Target: "http://example.com", Status: utils.StatusCancelled}
	require.NoError(t, preset.Validate())
	preset.Generate()
	assert.Equal(t, utils.StatusCancelled, preset.Status)
}

func TestMaxAttempts(t *testing.T) {
	custom := &ShortURL{Target: "http://example.com", Key: "x"}
	require.NoError(t, custom.Validate())
	assert.Equal(t, 1, custom.MaxAttempts())

	gen := &ShortURL{Target: "http://example.com"}
	require.NoError(t, gen.Validate())
	assert.Equal(t, 10, gen.MaxAttempts())
}

func TestParseIDAndWithID(t *testing.T) {
	u := &ShortURL{}
	id, err := u.ParseID("abc")
	require.NoError(t, err)
	assert.Equal(t, "abc", id)

	u.WithID("xyz")
	assert.Equal(t, "xyz", u.Key)
}

func TestGetLimitExceededMessage(t *testing.T) {
	// within limits
	msg, retry := GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 5, HourlyLimit: 5}, "")
	assert.Empty(t, msg)
	assert.Equal(t, 0, retry)

	// total exceeded -> retry-after is -1 (never resets)
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 0, DailyLimit: 5, HourlyLimit: 5}, "")
	assert.Contains(t, msg, "Total limit")
	assert.Equal(t, -1, retry)

	// daily exceeded -> positive retry-after, at most 24h (guards the seconds() fix)
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 0, HourlyLimit: 5}, "")
	assert.Contains(t, msg, "tomorrow")
	assert.Greater(t, retry, 0)
	assert.LessOrEqual(t, retry, 24*3600)

	// hourly exceeded -> positive retry-after, at most 1h
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 5, HourlyLimit: 0}, "")
	assert.Equal(t, "Hourly limit of this URL is exceeded. Try again at the beginning of the next hour", msg)
	assert.Greater(t, retry, 0)
	assert.LessOrEqual(t, retry, 3600)

	// the longest wait wins: a used-up total never resets, a used-up day outlasts the hour
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 0, DailyLimit: 0, HourlyLimit: 0}, "")
	assert.Contains(t, msg, "Total limit")
	assert.Equal(t, -1, retry)
	msg, _ = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 0, HourlyLimit: 0}, "")
	assert.Contains(t, msg, "Daily limit")

	// the visitor's language (Accept-Language), English when not shipped
	msg, _ = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 5, HourlyLimit: 0}, "ru-RU,ru;q=0.9")
	assert.Equal(t, limitMessages["ru"][LimitHour], msg)
	msg, _ = GetLimitExceededMessage(&ShortURL{TotalLimit: 0, DailyLimit: 5, HourlyLimit: 5}, "he-IL")
	assert.Equal(t, limitMessages["he"][LimitTotal], msg)
	msg, _ = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 0, HourlyLimit: 5}, "fr")
	assert.Contains(t, msg, "Daily limit")
	for lang, msgs := range limitMessages {
		for _, period := range []string{LimitTotal, LimitDay, LimitHour} {
			assert.NotEmpty(t, msgs[period], "%s %s", lang, period)
		}
	}
}

// ---- DB-backed ----

func TestCreateShortURLGenerated(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		url, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com"}`), nil, nil)
		require.NoError(t, err)

		assert.NotEmpty(t, url.Key)
		assert.Equal(t, "http://example.com", url.Target)
		assert.Equal(t, utils.StatusActive, url.Status)
		// zero limits default to "unlimited"
		assert.Equal(t, math.MaxInt32, url.TotalLimit)
		assert.Equal(t, math.MaxInt32, url.DailyLimit)
		assert.Equal(t, math.MaxInt32, url.HourlyLimit)

		got, err := service.Retrieve(context.Background(), RetrieveSQL, url.Key, nil, func(u *ShortURL) (*ShortURL, error) { return u, nil })
		require.NoError(t, err)
		assert.Equal(t, "http://example.com", got.Target)
	})
}

func TestCreateShortURLCustomKey(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		url, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com","key":"mykey"}`), nil, nil)
		require.NoError(t, err)
		assert.Equal(t, "mykey", url.Key)
	})
}

func TestCreateShortURLDefaultsCustomerID(t *testing.T) {
	// shorturl.customer_id has a FK to customer, so the owner must exist.
	db.WithTables(t, append([]string{"customer"}, statsTables...), func() {
		owner, err := service.Create(context.Background(), customer.CreateSQL, []byte(`{"email":"owner@example.com","name":"Owner"}`))
		require.NoError(t, err)

		url, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com"}`), nil, &owner.ID)
		require.NoError(t, err)
		require.NotNil(t, url.CustomerID)
		assert.Equal(t, owner.ID, *url.CustomerID)
	})
}

// A free-plan org cannot mint a custom short code; bumping the plan unlocks it.
func TestCreateShortURLCustomKeyEntitlement(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Keys"}`))
		require.NoError(t, err)

		_, err = CreateShortURL(ctx, []byte(`{"target":"http://example.com","key":"vanity"}`), &org.ID, nil)
		assert.ErrorIs(t, err, service.ErrForbidden)

		_, err = organization.SetPlan(ctx, org.ID, 1)
		require.NoError(t, err)

		url, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","key":"vanity"}`), &org.ID, nil)
		require.NoError(t, err)
		assert.Equal(t, "vanity", url.Key)
	})
}

// A free-plan org is capped at the plan's short-URL quota.
func TestCreateShortURLQuotaEntitlement(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Quota"}`))
		require.NoError(t, err)

		ent, err := entitlement.For(ctx, 0)
		require.NoError(t, err)
		quota := ent.MaxShortURLs
		for i := 0; i < quota; i++ {
			_, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com"}`), &org.ID, nil)
			require.NoError(t, err)
		}
		n, err := CountForOrg(ctx, org.ID)
		require.NoError(t, err)
		assert.Equal(t, quota, n)

		// the next one is over quota
		_, err = CreateShortURL(ctx, []byte(`{"target":"http://example.com"}`), &org.ID, nil)
		assert.ErrorIs(t, err, service.ErrForbidden)
	})
}

// A custom code reserved (approved) by a brand can't be registered by a stranger.
func TestCreateShortURLRejectsReservedCode(t *testing.T) {
	db.WithTables(t, append([]string{"organization", "protected_entry"}, statsTables...), func() {
		ctx := context.Background()
		owner, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"CNN"}`))
		require.NoError(t, err)

		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx,
			"INSERT INTO protected_entry (id, kind, value, skeleton, organization_id, status) VALUES ($1, 'shortcode', 'cnn', 'cnn', $2, 'approved')",
			service.UUID(), owner.ID)
		conn.Release()
		require.NoError(t, err)

		other, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"Other"}`))
		require.NoError(t, err)
		_, err = CreateShortURL(ctx, []byte(`{"target":"http://example.com","key":"cnn"}`), &other.ID, nil)
		assert.ErrorIs(t, err, service.ErrForbidden)
	})
}

// A target the risk screener flags (here a digit-typosquat of google) is refused up front.
func TestCreateShortURLRejectsPhishing(t *testing.T) {
	_, err := CreateShortURL(context.Background(), []byte(`{"target":"https://g00gle.com/login"}`), nil, nil)
	assert.ErrorIs(t, err, service.ErrUnsafeURL)
}

// A blocked target is logged; after a superadmin override it shortens successfully.
func TestBlockedAttemptLoggedAndOverridable(t *testing.T) {
	db.WithTables(t, append([]string{"blocked_attempt", "customer"}, statsTables...), func() {
		ctx := context.Background()
		const target = `https://g00gle.com/login`

		reviewer, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"su@test.io","name":"SU"}`))
		require.NoError(t, err)

		_, err = CreateShortURL(ctx, []byte(`{"target":"`+target+`"}`), nil, nil)
		require.ErrorIs(t, err, service.ErrUnsafeURL)

		// it was logged for review
		list, err := blocked.List(ctx, blocked.StatusBlocked)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, blocked.KindTarget, list[0].Kind)

		// superadmin overrides it → now it shortens
		require.NoError(t, blocked.SetStatus(ctx, list[0].ID, blocked.StatusAllowed, reviewer.ID, "false positive"))
		su, err := CreateShortURL(ctx, []byte(`{"target":"`+target+`"}`), nil, nil)
		require.NoError(t, err)
		assert.NotEmpty(t, su.Key)
	})
}

// With no explicit expiry, a free-plan link's validUntil is clamped to the plan's max TTL
// (30 days) instead of the far-future default.
func TestCreateShortURLClampsTTL(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"TTL"}`))
		require.NoError(t, err)

		su, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com"}`), &org.ID, nil)
		require.NoError(t, err)
		assert.True(t, su.ValidUntil.Before(time.Now().AddDate(0, 0, 31)), "validUntil should be clamped under 31 days, got %v", su.ValidUntil)
		assert.True(t, su.ValidUntil.After(time.Now().AddDate(0, 0, 29)), "validUntil should be ~30 days out, got %v", su.ValidUntil)
	})
}

// An explicit expiry inside the plan's cap is preserved (round-trips through create).
func TestCreateShortURLKeepsExplicitTTL(t *testing.T) {
	db.WithTables(t, append([]string{"organization"}, statsTables...), func() {
		ctx := context.Background()
		org, err := service.Create(ctx, organization.CreateSQL, []byte(`{"name":"TTL2"}`))
		require.NoError(t, err)

		until := time.Now().Add(24 * time.Hour).UTC()
		body := fmt.Sprintf(`{"target":"http://example.com","validUntil":%q}`, until.Format(time.RFC3339Nano))
		su, err := CreateShortURL(ctx, []byte(body), &org.ID, nil)
		require.NoError(t, err)
		assert.WithinDuration(t, until, su.ValidUntil, time.Second)
	})
}

func TestCreateShortURLValidationError(t *testing.T) {
	// missing target fails validation before touching the DB
	_, err := CreateShortURL(context.Background(), []byte(`{"key":"nokey"}`), nil, nil)
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestValidForRedirect(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		url, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com"}`), nil, nil)
		require.NoError(t, err)

		// RetrieveValidSQL (the redirect query) returns the limits as what is left; unset limits stay MaxInt32
		got, err := service.RetrieveValue(context.Background(), RetrieveValidSQL, url.Key)
		require.NoError(t, err)
		assert.Equal(t, "http://example.com", got.Target)
		assert.Equal(t, math.MaxInt32, got.TotalLimit)

		// the clicks recorded count against the limits that are set: lifetime (with the archived months'
		// clicks), today and this hour (UTC)
		limited, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com","totalLimit":10,"dailyLimit":5,"hourlyLimit":4}`), nil, nil)
		require.NoError(t, err)
		conn, err := sdb.Get(context.Background())
		require.NoError(t, err)
		defer conn.Release()
		// 5 archived clicks, 2 of them bots: only the 3 humans use up the total
		_, err = conn.Exec(context.Background(), "UPDATE shorturl SET archived_clicks = 5, archived_bot_clicks = 2 WHERE key = $1", limited.Key)
		require.NoError(t, err)
		for i := 0; i < 2; i++ {
			_, err = conn.Exec(context.Background(), `INSERT INTO click_event (ts, key, country, referrer, device, os, browser)
				VALUES (now(), $1, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, limited.Key)
			require.NoError(t, err)
		}
		got, err = service.RetrieveValue(context.Background(), RetrieveValidSQL, limited.Key)
		require.NoError(t, err)
		assert.Equal(t, []int{5, 3, 2}, []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit})
	})
}

// TestBotsDontUseUpLimits: bot clicks are stored but never count against a limit (Analytics excludes them
// too); human clicks do. Once humans used a limit up, the link is refused to everyone, bots included.
func TestBotsDontUseUpLimits(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		ctx := context.Background()
		url, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","totalLimit":3,"dailyLimit":3,"hourlyLimit":3}`), nil, nil)
		require.NoError(t, err)
		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		click := func(bot bool) {
			_, err := conn.Exec(ctx, `INSERT INTO click_event (ts, key, bot, country, referrer, device, os, browser)
				VALUES (now(), $1, $2, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, url.Key, bot)
			require.NoError(t, err)
		}
		left := func() []int {
			got, err := service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
			require.NoError(t, err)
			return []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit}
		}

		for i := 0; i < 10; i++ {
			click(true)
		}
		assert.Equal(t, []int{3, 3, 3}, left(), "bots use up nothing")

		click(false)
		click(false)
		assert.Equal(t, []int{1, 1, 1}, left(), "humans do")
		got, err := service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{LimitTotal, LimitDay, LimitHour}, LimitsUsedUp(got), "the next human click uses them up")
		msg, _ := GetLimitExceededMessage(got, "")
		assert.Empty(t, msg, "a bot is still let through with one left")

		click(false)
		assert.Equal(t, []int{0, 0, 0}, left())
		got, err = service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
		require.NoError(t, err)
		msg, _ = GetLimitExceededMessage(got, "")
		assert.Contains(t, msg, "Total limit", "used up by humans: refused to every visitor, bots too")
	})
}

// TestLimitCountStopsAtLimit: the redirect lookup counts a limit's clicks only up to the limit, so clicks
// past it read as 0 left (not negative), with archived months' clicks counted against the total first.
func TestLimitCountStopsAtLimit(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		ctx := context.Background()
		url, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","totalLimit":10,"dailyLimit":3,"hourlyLimit":2}`), nil, nil)
		require.NoError(t, err)
		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		defer conn.Release()
		for i := 0; i < 5; i++ { // more than the day and hour allow (clicks that got through concurrently)
			_, err = conn.Exec(ctx, `INSERT INTO click_event (ts, key, country, referrer, device, os, browser)
				VALUES (now(), $1, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, url.Key)
			require.NoError(t, err)
		}
		left := func() []int {
			got, err := service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
			require.NoError(t, err)
			return []int{got.TotalLimit, got.DailyLimit, got.HourlyLimit}
		}
		assert.Equal(t, []int{5, 0, 0}, left(), "day and hour are used up: 0 left, counting stopped at the limit")

		// 4 archived human clicks (and 2 archived bot clicks, which don't count): 4 + 5 of 10 used
		_, err = conn.Exec(ctx, "UPDATE shorturl SET archived_clicks = 6, archived_bot_clicks = 2 WHERE key = $1", url.Key)
		require.NoError(t, err)
		assert.Equal(t, 1, left()[0])

		// archived clicks alone past the total: nothing is counted and the total is used up
		_, err = conn.Exec(ctx, "UPDATE shorturl SET archived_clicks = 14, archived_bot_clicks = 2 WHERE key = $1", url.Key)
		require.NoError(t, err)
		assert.LessOrEqual(t, left()[0], 0)
		got, err := service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
		require.NoError(t, err)
		period, _ := LimitExceeded(got, time.Now())
		assert.Equal(t, LimitTotal, period)
	})
}

// TestLimitIsolatedPerPeriod is the regression test for the old accumulation bug: a counter
// maxed out in a DIFFERENT period must not block the current one.
func TestLimitIsolatedPerPeriod(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		ctx := context.Background()
		url, err := CreateShortURL(ctx, []byte(`{"target":"http://example.com","hourlyLimit":1,"dailyLimit":1}`), nil, nil)
		require.NoError(t, err)

		// fully exhaust the limits in an earlier period: 3 clicks yesterday
		yesterday := time.Now().UTC().AddDate(0, 0, -1)
		conn, err := sdb.Get(ctx)
		require.NoError(t, err)
		_, err = conn.Exec(ctx, "SELECT click_ensure_partition($1::date)", yesterday.Format(time.DateOnly))
		require.NoError(t, err)
		for i := 0; i < 3; i++ {
			_, err = conn.Exec(ctx, `INSERT INTO click_event (ts, key, country, referrer, device, os, browser)
				VALUES ($1, $2, 'UNKNOWN', '(direct)', 'desktop', 'other', 'other')`, yesterday, url.Key)
			require.NoError(t, err)
		}
		conn.Release()

		// today's limits are still full — yesterday's clicks are outside the current day and hour
		got, err := service.RetrieveValue(ctx, RetrieveValidSQL, url.Key)
		require.NoError(t, err)
		msg, _ := GetLimitExceededMessage(got, "")
		assert.Empty(t, msg, "a different period's maxed counter must not block the current period")
	})
}

// TestAutoBlockOnRepeatedPhishing: a user who submits flagged targets past their maxBlockedAttempts
// entitlement (free = 3) is auto-blocked with a note.
func TestAutoBlockOnRepeatedPhishing(t *testing.T) {
	db.WithTables(t, append([]string{"blocked_attempt", "customer", "organization", "membership"}, statsTables...), func() {
		ctx := context.Background()
		u, err := service.Create(ctx, customer.CreateSQL, []byte(`{"email":"abuser@test.io","name":"A"}`))
		require.NoError(t, err)

		body := []byte(`{"target":"https://g00gle.com/login"}`)
		for i := 0; i < 3; i++ { // free tolerates 3 flagged submissions
			_, err = CreateShortURL(ctx, body, nil, &u.ID)
			require.ErrorIs(t, err, service.ErrUnsafeURL)
		}

		status, note, err := customer.StatusOf(ctx, u.ID)
		require.NoError(t, err)
		assert.Equal(t, utils.StatusBlocked, status)
		assert.Contains(t, note, "auto-blocked")
	})
}

func TestLimitsUsedUp(t *testing.T) {
	assert.Empty(t, LimitsUsedUp(&ShortURL{TotalLimit: 5, DailyLimit: 2, HourlyLimit: math.MaxInt32}))
	assert.Equal(t, []string{"total"}, LimitsUsedUp(&ShortURL{TotalLimit: 1, DailyLimit: 2, HourlyLimit: 3}))
	assert.Equal(t, []string{"day", "hour"}, LimitsUsedUp(&ShortURL{TotalLimit: 9, DailyLimit: 1, HourlyLimit: 1}))
	assert.Empty(t, LimitsUsedUp(&ShortURL{TotalLimit: 0}), "already used up: refused, not reported again")
}
