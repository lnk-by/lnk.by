package stats

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/db"
	testdb "github.com/lnk.by/shared/test/db"
)

// City geo (docs/ANALYTICS.md, "Cities"). The GeoIP lookup itself is tested in package maxmind with a fake
// database; here: the edge headers, cleaning, storing and reading cities.

func TestEdgeLocation(t *testing.T) {
	t.Setenv("GEO_COUNTRY_HEADER", "CloudFront-Viewer-Country")
	t.Setenv("GEO_REGION_HEADER", "CloudFront-Viewer-Country-Region-Name")
	t.Setenv("GEO_CITY_HEADER", "CloudFront-Viewer-City")
	h := map[string]string{
		"CloudFront-Viewer-Country":             "il",
		"CloudFront-Viewer-Country-Region-Name": "Tel%20Aviv%20District",
		"CloudFront-Viewer-City":                "Tel%20Aviv",
	}
	get := func(n string) string { return h[n] }
	assert.Equal(t, Location{Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"}, EdgeLocation(get))

	t.Setenv("GEO_CITY", "off")
	assert.Equal(t, Location{Country: "IL"}, EdgeLocation(get), "GEO_CITY=off drops the edge city too")
}

func TestResolveLocation(t *testing.T) {
	ctx := context.Background()
	// an edge place wins whole
	assert.Equal(t, Location{Country: "IL", Region: "Haifa District", City: "Haifa"},
		ResolveLocation(ctx, Location{Country: "il", Region: "Haifa District", City: "Haifa"}, "198.51.100.1", nil))
	// an edge city without a country is ignored (no database in unit tests: nothing else resolves)
	assert.Equal(t, Location{}, ResolveLocation(ctx, Location{City: "Haifa"}, "198.51.100.1", nil))
	// an edge country alone stays country-only when the database knows nothing
	assert.Equal(t, Location{Country: "DE"}, ResolveLocation(ctx, Location{Country: "de"}, "198.51.100.1", nil))
}

func TestCleanPlace(t *testing.T) {
	assert.Equal(t, "Tel Aviv", cleanPlace("  Tel Aviv "))
	assert.Equal(t, "ab", cleanPlace("a|b"), "the value separator never reaches a stored name")
	assert.Equal(t, "ab", cleanPlace("a\x00\nb"))
	assert.Equal(t, "", cleanPlace("\xff\xfe"), "invalid UTF-8 is dropped")
	long := strings.Repeat("ж", 100)
	assert.Equal(t, 64, len([]rune(cleanPlace(long))), "bounded in characters, not bytes")
}

func TestClickOfCity(t *testing.T) {
	c := ClickOf(Event{Key: "k", Country: "il", Region: "Tel Aviv District", City: "Tel Aviv"})
	assert.Equal(t, "IL", c.Country)
	assert.Equal(t, "Tel Aviv District", c.Region)
	assert.Equal(t, "Tel Aviv", c.City)

	c = ClickOf(Event{Key: "k", Region: "Tel Aviv District", City: "Tel Aviv"})
	assert.Equal(t, CountryUnknown, c.Country)
	assert.Empty(t, c.City, "no city without a country")

	c = ClickOf(Event{Key: "k", Country: "IL", Region: "Tel Aviv District"})
	assert.Empty(t, c.Region, "a region alone is not kept")
	assert.Equal(t, "IL|Tel Aviv District|Tel Aviv", CityValue("IL", "Tel Aviv District", "Tel Aviv"))
}

// placed inserts n human (or bot) clicks of key at ts in a city ("" = none).
func placed(t *testing.T, n int, key string, org uuid.UUID, ts time.Time, bot bool, country, region, city string) {
	t.Helper()
	for range n {
		exec(t, `INSERT INTO click_event (ts, key, org_id, bot, country, referrer, device, os, browser, region, city)
			VALUES ($1, $2, $3, $4, $5, '(direct)', 'desktop', 'windows', 'chrome', NULLIF($6, ''), NULLIF($7, ''))`,
			ts, key, org, bot, country, region, city)
	}
}

func TestProcessStoresCity(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "organization", "click_event"}, func() {
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('citykey', 'https://example.com', $1)", org)
		require.NoError(t, Process(context.Background(), Event{Key: "citykey", Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv",
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0 Safari/537.36", Timestamp: time.Now()}))
		require.NoError(t, Process(context.Background(), Event{Key: "citykey", Country: "DE", Timestamp: time.Now(),
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/120.0.0.0 Safari/537.36"}))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'citykey' AND city = 'Tel Aviv' AND region = 'Tel Aviv District' AND country = 'IL'"))
		assert.Equal(t, 1, testdb.ScanInt(t, "SELECT count(*) FROM click_event WHERE key = 'citykey' AND city IS NULL AND region IS NULL AND country = 'DE'"))
	})
}

func TestSummarizeCities(t *testing.T) {
	testdb.WithTables(t, []string{"shorturl", "organization", "click_event"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name) VALUES ($1, 'A')", org)
		exec(t, "INSERT INTO shorturl (key, target, organization_id) VALUES ('c1', 'https://e.x', $1)", org)
		d := time.Now().UTC().AddDate(0, 0, -2)
		ts := time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, time.UTC)
		placed(t, 3, "c1", org, ts, false, "IL", "Tel Aviv District", "Tel Aviv")
		placed(t, 2, "c1", org, ts, false, "IL", "Haifa District", "Haifa")
		placed(t, 1, "c1", org, ts, false, "DE", "", "Berlin")
		placed(t, 4, "c1", org, ts, false, "US", "", "") // no city
		placed(t, 5, "c1", org, ts, true, "IL", "Tel Aviv District", "Tel Aviv")

		q := SummaryQuery{Scope: Scope{OrgID: &org}, From: d.AddDate(0, 0, -1), To: d.AddDate(0, 0, 1), Loc: time.UTC, HistoryDays: -1}
		s, err := Summarize(ctx, q, 3)
		require.NoError(t, err)
		assert.NotContains(t, s.Dims, DimCity, "no cities without the cityStats switch")
		assert.Equal(t, 5, s.Dims[DimCountry]["IL"], "other breakdowns are unchanged")

		q.CityStats = true
		s, err = Summarize(ctx, q, 3)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{
			"IL|Tel Aviv District|Tel Aviv": 3, "IL|Haifa District|Haifa": 2, "DE||Berlin": 1,
		}, s.Dims[DimCity], "humans only; clicks without a city are left out")

		// below level 3 the switch still gives cities (and only them)
		s, err = Summarize(ctx, q, 2)
		require.NoError(t, err)
		assert.Equal(t, 3, s.Dims[DimCity]["IL|Tel Aviv District|Tel Aviv"])
		assert.NotContains(t, s.Dims, DimCountry)

		// narrowed by country (clicking a country narrows cities), and by a city
		q.Filters = Filters{DimCountry: {"IL"}}
		s, err = Summarize(ctx, q, 3)
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"IL|Tel Aviv District|Tel Aviv": 3, "IL|Haifa District|Haifa": 2}, s.Dims[DimCity])
		q.Filters = Filters{DimCity: {"IL|Haifa District|Haifa"}}
		s, err = Summarize(ctx, q, 3)
		require.NoError(t, err)
		assert.Equal(t, 2, s.Total)

		// a city series
		q.Filters, q.Series = nil, DimCity
		s, err = Summarize(ctx, q, 3)
		require.NoError(t, err)
		require.NotNil(t, s.Series)
		assert.Equal(t, "IL|Tel Aviv District|Tel Aviv", s.Series.Values[0])

		// the export's breakdown rows carry cities only with the switch
		cityRows := func(cities bool) int {
			q := q
			q.Series, q.CityStats = "", cities
			n := 0
			require.NoError(t, ExportTable(ctx, q, TableBreakdowns, 3, func(row []any) error {
				if row[2] == DimCity {
					n += row[4].(int)
				}
				return nil
			}))
			return n
		}
		assert.Equal(t, 6, cityRows(true))
		assert.Equal(t, 0, cityRows(false))

		// the per-link statistics
		st, err := Retrieve(ctx, "c1", time.Time{})
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"IL|Tel Aviv District|Tel Aviv": 3, "IL|Haifa District|Haifa": 2, "DE||Berlin": 1}, st.ByCity)
		csv, err := CSV(st)
		require.NoError(t, err)
		assert.Contains(t, csv, "city,IL|Haifa District|Haifa,2")
	})
}

// TestMigration0067: the city columns and the city_stats switch are added (seeded per plan), and running the
// migration again changes nothing. Runs on minimal pre-migration tables in a scratch schema.
func TestMigration0067(t *testing.T) {
	ctx := context.Background()
	sql, err := os.ReadFile("../../db/migrations/0067_city_geo.sql")
	require.NoError(t, err)
	conn, err := db.Get(ctx)
	require.NoError(t, err)
	defer conn.Release()
	run := func(q string) {
		t.Helper()
		_, err := conn.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	scan := func(q string) int {
		t.Helper()
		var n int
		require.NoError(t, conn.QueryRow(ctx, q).Scan(&n), q)
		return n
	}
	run("DROP SCHEMA IF EXISTS m0067 CASCADE; CREATE SCHEMA m0067")
	defer func() {
		_, _ = conn.Exec(ctx, "RESET search_path; DROP SCHEMA IF EXISTS m0067 CASCADE")
	}()
	run("SET search_path TO m0067")
	run(`CREATE TABLE click_event (ts TIMESTAMPTZ NOT NULL, key VARCHAR(32) NOT NULL, country VARCHAR(8) NOT NULL) PARTITION BY RANGE (ts);
		CREATE TABLE click_event_y2026m12 PARTITION OF click_event FOR VALUES FROM ('2026-12-01') TO ('2027-01-01');
		INSERT INTO click_event VALUES ('2026-12-15', 'k', 'IL');
		CREATE TABLE entitlement (id VARCHAR(32) PRIMARY KEY);
		INSERT INTO entitlement (id) VALUES ('root'), ('def:org:1'), ('def:org:2'), ('def:usr:3'), ('custom1');
		CREATE TABLE feature_option (feature VARCHAR(64), value VARCHAR(128), label VARCHAR(64), sort INT, PRIMARY KEY (feature, value));
		CREATE TABLE feature_price (feature VARCHAR(64), value VARCHAR(128), currency CHAR(3), amount_minor INT, PRIMARY KEY (feature, value, currency))`)
	for range 2 {
		run(string(sql))
		assert.Equal(t, 1, scan("SELECT count(*) FROM click_event_y2026m12 WHERE city IS NULL AND region IS NULL"), "partitions get the columns")
		assert.Equal(t, 2, scan("SELECT count(*) FROM entitlement WHERE city_stats"))
		assert.Equal(t, 2, scan("SELECT count(*) FROM entitlement WHERE NOT city_stats"))
		assert.Equal(t, 1, scan("SELECT count(*) FROM entitlement WHERE city_stats IS NULL AND id = 'custom1'"), "override bundles inherit")
		assert.Equal(t, 2, scan("SELECT count(*) FROM feature_price WHERE feature = 'city_stats'"))
	}
	run("UPDATE entitlement SET city_stats = false WHERE id = 'def:org:2'")
	run(string(sql))
	assert.Equal(t, 0, scan("SELECT count(*) FROM entitlement WHERE id = 'def:org:2' AND city_stats"), "a value a superadmin chose stays")
}
