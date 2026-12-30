package maxmind

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/test/mmdb"
)

// Real .mmdb files (written by shared/test/mmdb) through the real geoip2 reader: openDB, Init, Watch.

var built = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func cityRecords() []mmdb.Record {
	return []mmdb.Record{
		{Network: "203.0.113.0/24", Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"},
		{Network: "198.51.100.0/25", Country: "DE"}, // a country without a city
		{Network: "192.0.2.128/25", Country: "FR", City: "Paris"},
	}
}

// fresh empties the loaded database and restores it after the test.
func fresh(t *testing.T) {
	t.Helper()
	prev := cur.Load()
	cur.Store(nil)
	t.Cleanup(func() { cur.Store(prev) })
}

func writeDB(t *testing.T, path, dbType string, recs ...mmdb.Record) {
	t.Helper()
	require.NoError(t, mmdb.Write(path, dbType, built, recs...))
}

func TestRealCityFile(t *testing.T) {
	fresh(t)
	path := filepath.Join(t.TempDir(), "GeoLite2-City.mmdb")
	writeDB(t, path, "GeoLite2-City", cityRecords()...)
	t.Setenv("GEOIP_DB", path)
	require.NoError(t, load())

	assert.Equal(t, Location{Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"}, Lookup("203.0.113.200"))
	assert.Equal(t, Location{Country: "DE"}, Lookup("198.51.100.1"))
	assert.Equal(t, Location{Country: "FR", City: "Paris"}, Lookup("192.0.2.200"), "a city without a region")
	assert.Equal(t, Location{}, Lookup("198.51.100.200"), "outside every network")
	assert.Equal(t, Location{}, Lookup("192.0.2.1"))
	assert.Equal(t, Location{}, Lookup("::1"), "an IPv6 address in an IPv4 database resolves to nothing")
	assert.Equal(t, Location{}, Lookup(""))

	st := Status()
	assert.True(t, st.Resolver)
	assert.True(t, st.Loaded)
	assert.Equal(t, path, st.Path)
	assert.Equal(t, "GeoLite2-City", st.Type)
	assert.Equal(t, "maxmind", st.Vendor)
	require.NotNil(t, st.Built)
	assert.True(t, st.Built.Equal(built))
	assert.True(t, st.HasCities)
	assert.True(t, st.City)
	assert.False(t, st.CityDisabled)
}

func TestRealCountryFile(t *testing.T) {
	fresh(t)
	path := filepath.Join(t.TempDir(), "dbip-country-lite.mmdb")
	// a Country database never answers with a city, even if a record carried one
	writeDB(t, path, "DBIP-Country-Lite", cityRecords()...)
	t.Setenv("GEOIP_DB", "")
	t.Setenv("GEOIP_DIR", filepath.Dir(path))
	require.NoError(t, load())
	assert.Equal(t, Location{Country: "IL"}, Lookup("203.0.113.7"))
	st := Status()
	assert.Equal(t, "dbip", st.Vendor)
	assert.False(t, st.HasCities)
	assert.False(t, st.City)
}

func TestRealFileGeoCityOff(t *testing.T) {
	fresh(t)
	path := filepath.Join(t.TempDir(), "x.mmdb")
	writeDB(t, path, "DBIP-City-Lite", cityRecords()...)
	t.Setenv("GEOIP_DB", path)
	t.Setenv("GEO_CITY", "no")
	require.NoError(t, load())
	assert.Equal(t, Location{Country: "IL"}, Lookup("203.0.113.7"))
	assert.False(t, CityEnabled())
	st := Status()
	assert.True(t, st.HasCities)
	assert.False(t, st.City)
	assert.True(t, st.CityDisabled)
}

func TestRealFileUnusable(t *testing.T) {
	fresh(t)
	dir := t.TempDir()
	notMMDB := filepath.Join(dir, "garbage.mmdb")
	require.NoError(t, os.WriteFile(notMMDB, []byte("not a database"), 0o600))
	t.Setenv("GEOIP_DB", notMMDB)
	assert.Error(t, load(), "a file that is no database")

	unknown := filepath.Join(dir, "unknown.mmdb")
	writeDB(t, unknown, "Acme-Geo", cityRecords()...)
	t.Setenv("GEOIP_DB", unknown)
	assert.Error(t, load(), "a database type geoip2 does not know")

	t.Setenv("GEOIP_DB", dir) // a directory
	assert.Error(t, load())
	assert.Nil(t, cur.Load(), "nothing loaded")

	// An ASN database opens (geoip2 knows the type) but can't answer City lookups: it counts as loaded, and
	// every lookup resolves to nothing. Pinned as it behaves today (Status reports it loaded).
	asn := filepath.Join(dir, "asn.mmdb")
	writeDB(t, asn, "GeoLite2-ASN", cityRecords()...)
	t.Setenv("GEOIP_DB", asn)
	require.NoError(t, load())
	assert.Equal(t, Location{}, Lookup("203.0.113.7"))
	assert.False(t, Status().HasCities)
}

// TestStatusWithoutResolver: a process that never called Init (the AWS API lambda) knows nothing about the
// database; the attribution vendor comes from GEOIP_VENDOR.
func TestStatusWithoutResolver(t *testing.T) {
	fresh(t)
	prev := inited.Load()
	inited.Store(false)
	t.Cleanup(func() { inited.Store(prev) })

	t.Setenv("GEOIP_VENDOR", "")
	st := Status()
	assert.Equal(t, Info{Vendor: "maxmind"}, st)
	t.Setenv("GEOIP_VENDOR", " DBIP ")
	assert.Equal(t, "dbip", Status().Vendor)
	t.Setenv("GEOIP_VENDOR", "acme")
	assert.Equal(t, "maxmind", Status().Vendor, "an unknown vendor is the default")
	t.Setenv("GEO_CITY", "off")
	assert.True(t, Status().CityDisabled)

	// a resolver without a database: nothing loaded, and no vendor guessed
	inited.Store(true)
	st = Status()
	assert.True(t, st.Resolver)
	assert.False(t, st.Loaded)
	assert.Empty(t, st.Vendor)
}

// TestInitOnce: Init loads the database once and later calls answer the first result, whatever changed.
func TestInitOnce(t *testing.T) {
	fresh(t)
	path := filepath.Join(t.TempDir(), "GeoLite2-City.mmdb")
	writeDB(t, path, "GeoLite2-City", cityRecords()...)
	t.Setenv("GEOIP_DB", path)
	require.NoError(t, Init())
	assert.Equal(t, "IL", IPToCountry(t.Context(), "203.0.113.7"))
	assert.True(t, Status().Resolver)

	t.Setenv("GEOIP_DB", filepath.Join(t.TempDir(), "missing.mmdb"))
	assert.NoError(t, Init(), "the first result")
	assert.Equal(t, "IL", IPToCountry(t.Context(), "203.0.113.7"), "still the first database")
}

// TestWatch: a database that appears later is picked up, a replaced one (here a Country database) too, a
// broken replacement keeps the current one, and Watch returns when its context ends.
func TestWatch(t *testing.T) {
	fresh(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "GeoLite2-City.mmdb")
	t.Setenv("GEOIP_DB", path)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { Watch(ctx, 5*time.Millisecond); close(done) }()

	eventually := func(msg string, ok func() bool) {
		t.Helper()
		require.Eventually(t, ok, 5*time.Second, 5*time.Millisecond, msg)
	}
	time.Sleep(20 * time.Millisecond) // a few ticks with no file: nothing loaded, no error
	assert.False(t, Status().Loaded)

	// written under another name and renamed in, as scripts/geoip-download.sh does
	tmp := filepath.Join(dir, "new.tmp")
	writeDB(t, tmp, "GeoLite2-City", cityRecords()...)
	require.NoError(t, os.Rename(tmp, path))
	eventually("the database that appeared", func() bool { return Lookup("203.0.113.7").City == "Tel Aviv" })

	writeDB(t, tmp, "GeoLite2-Country", mmdb.Record{Network: "203.0.113.0/24", Country: "PT"})
	later := time.Now().Add(time.Minute)
	require.NoError(t, os.Chtimes(tmp, later, later))
	require.NoError(t, os.Rename(tmp, path))
	eventually("the replaced database", func() bool { return Lookup("203.0.113.7") == Location{Country: "PT"} })
	assert.False(t, Status().City)

	// renamed in too: overwriting the loaded file in place would change the memory-mapped database under
	// its reader (scripts/geoip-download.sh never does)
	require.NoError(t, os.WriteFile(tmp, []byte("truncated download"), 0o600))
	require.NoError(t, os.Rename(tmp, path))
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, Location{Country: "PT"}, Lookup("203.0.113.7"), "a broken file keeps the current database")

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Watch did not return after its context ended")
	}
}

func TestWatchDisabled(t *testing.T) {
	done := make(chan struct{})
	go func() { Watch(t.Context(), 0); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Watch with no interval returns at once")
	}
}
