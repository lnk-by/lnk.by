package shorturl

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/lnk.by/shared/service"
	"github.com/lnk.by/shared/service/customer"
	"github.com/lnk.by/shared/service/entitlement"
	"github.com/lnk.by/shared/service/organization"
	"github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tables touched by CreateShortURL: the shorturl row plus one row per counter.
var statsTables = []string{"shorturl", "total_count", "daily_count", "hourly_count", "useragent_count", "country_count"}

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
	msg, retry := GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 5, HourlyLimit: 5})
	assert.Empty(t, msg)
	assert.Equal(t, 0, retry)

	// total exceeded -> retry-after is -1 (never resets)
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 0, DailyLimit: 5, HourlyLimit: 5})
	assert.Contains(t, msg, "Total limit")
	assert.Equal(t, -1, retry)

	// daily exceeded -> positive retry-after, at most 24h (guards the seconds() fix)
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 0, HourlyLimit: 5})
	assert.Contains(t, msg, "tomorrow")
	assert.Greater(t, retry, 0)
	assert.LessOrEqual(t, retry, 24*3600)

	// hourly exceeded -> positive retry-after, at most 1h
	msg, retry = GetLimitExceededMessage(&ShortURL{TotalLimit: 5, DailyLimit: 5, HourlyLimit: 0})
	assert.Contains(t, msg, "next hour")
	assert.Greater(t, retry, 0)
	assert.LessOrEqual(t, retry, 3600)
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

		quota := entitlement.For(0).MaxShortURLs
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

func TestCreateShortURLValidationError(t *testing.T) {
	// missing target fails validation before touching the DB
	_, err := CreateShortURL(context.Background(), []byte(`{"key":"nokey"}`), nil, nil)
	assert.ErrorIs(t, err, service.ErrValidation)
}

func TestCreateShortURLSeedsStatsForRedirect(t *testing.T) {
	db.WithTables(t, statsTables, func() {
		url, err := CreateShortURL(context.Background(), []byte(`{"target":"http://example.com"}`), nil, nil)
		require.NoError(t, err)

		// RetrieveValidSQL (the redirect query) inner-joins the counter tables,
		// so it only returns a row if CreateShortURL seeded them.
		now := time.Now()
		day := fmt.Sprintf("day%03d", now.YearDay())
		hour := fmt.Sprintf("hour%02d", now.Hour())
		got, err := service.RetrieveValue(context.Background(), RetrieveValidSQL, url.Key, day, hour)
		require.NoError(t, err)
		assert.Equal(t, "http://example.com", got.Target)
	})
}
