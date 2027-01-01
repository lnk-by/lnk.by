package stats

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gofrs/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/service/stats/maxmind"
	testdb "github.com/lnk.by/shared/test/db"
	"github.com/lnk.by/shared/test/mmdb"
)

// geoDB loads a GeoLite2-City test database (shared/test/mmdb) for this package. It maps only
// 100.64.7.0/24 (IL, a city) and 100.64.8.0/24 (DE, no city), CGNAT addresses no other test here uses, so
// the tests that expect no database to resolve anything are unaffected. maxmind.Init runs once per process;
// the database stays loaded for the rest of the package's tests.
func geoDB(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "GeoLite2-City.mmdb")
	require.NoError(t, mmdb.Write(path, "GeoLite2-City", time.Now(),
		mmdb.Record{Network: "100.64.7.0/24", Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"},
		mmdb.Record{Network: "100.64.8.0/24", Country: "DE"},
	))
	t.Setenv("GEOIP_DB", path)
	require.NoError(t, maxmind.Init())
	require.Equal(t, "IL", maxmind.Lookup("100.64.7.1").Country, "the test database is loaded")
}

// TestResolveLocationWithDatabase: the order of sources (docs/ANALYTICS.md, "Cities") with a City database.
func TestResolveLocationWithDatabase(t *testing.T) {
	geoDB(t)
	ctx := context.Background()
	telAviv := Location{Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"}

	assert.Equal(t, telAviv, ResolveLocation(ctx, Location{}, "100.64.7.1", nil), "the database alone")
	assert.Equal(t, telAviv, ResolveLocation(ctx, Location{Country: "il"}, " 100.64.7.1 ", nil),
		"an edge country the database agrees with gets the database's city")
	assert.Equal(t, Location{Country: "DE"}, ResolveLocation(ctx, Location{Country: "DE"}, "100.64.7.1", nil),
		"an edge country never gets a city of another country")
	assert.Equal(t, Location{Country: "FR", Region: "Île-de-France", City: "Paris"},
		ResolveLocation(ctx, Location{Country: "FR", Region: "Île-de-France", City: "Paris"}, "100.64.7.1", nil),
		"a whole edge place wins over the database")
	assert.Equal(t, telAviv, ResolveLocation(ctx, Location{City: "Haifa"}, "100.64.7.1", nil),
		"an edge city without a country is ignored, the database answers")
	assert.Equal(t, Location{Country: "DE"}, ResolveLocation(ctx, Location{}, "100.64.8.1", nil), "a country without a city")
	assert.Equal(t, Location{}, ResolveLocation(ctx, Location{}, "100.64.9.1", nil), "an address the database doesn't know")
	assert.Equal(t, "IL", ResolveCountry(ctx, "", "100.64.7.1", nil))

}

// TestResolveLocationOrgHint: the organization's expectedCountry is the last resort, consulted only when
// neither the edge nor the database resolves a country, and it has no city.
func TestResolveLocationOrgHint(t *testing.T) {
	geoDB(t)
	testdb.WithTables(t, []string{"organization"}, func() {
		ctx := context.Background()
		org := uuid.Must(uuid.NewV4())
		exec(t, "INSERT INTO organization (id, name, expected_country) VALUES ($1, 'Hinted', 'pt')", org)

		assert.Equal(t, Location{Country: "PT"}, ResolveLocation(ctx, Location{}, "100.64.9.1", &org), "the hint, upper-cased")
		assert.Equal(t, Location{Country: "DE"}, ResolveLocation(ctx, Location{}, "100.64.8.1", &org), "the database before the hint")
		assert.Equal(t, Location{Country: "GB"}, ResolveLocation(ctx, Location{Country: "gb"}, "100.64.9.1", &org), "the edge before the hint")
		missing := uuid.Must(uuid.NewV4())
		assert.Equal(t, Location{}, ResolveLocation(ctx, Location{}, "100.64.9.1", &missing), "no such organization: unknown")
	})
}
