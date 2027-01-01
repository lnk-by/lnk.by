package maxmind

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oschwald/geoip2-golang"
)

// fakeDB answers every lookup with one record, standing in for an .mmdb file (no database is
// downloaded or checked in for tests).
type fakeDB struct {
	rec    *geoip2.City
	closed atomic.Bool
}

func (f *fakeDB) City(net.IP) (*geoip2.City, error) { return f.rec, nil }
func (f *fakeDB) Close() error                      { f.closed.Store(true); return nil }

func telAviv() *geoip2.City {
	rec := &geoip2.City{}
	rec.Country.IsoCode = "IL"
	rec.City.Names = map[string]string{"en": "Tel Aviv", "ru": "Тель-Авив"}
	rec.Subdivisions = []struct {
		Names     map[string]string `maxminddb:"names"`
		IsoCode   string            `maxminddb:"iso_code"`
		GeoNameID uint              `maxminddb:"geoname_id"`
	}{{Names: map[string]string{"en": "Tel Aviv District"}, IsoCode: "TA"}}
	rec.Location.Latitude, rec.Location.Longitude = 32.08, 34.78
	return rec
}

func use(t *testing.T, dbType string, rec *geoip2.City) {
	t.Helper()
	prev := cur.Load()
	cur.Store(&state{r: &fakeDB{rec: rec}, info: describe("test.mmdb", dbType, time.Time{})})
	t.Cleanup(func() { cur.Store(prev) })
}

func TestLookupCity(t *testing.T) {
	use(t, "GeoLite2-City", telAviv())
	got := Lookup("203.0.113.7")
	want := Location{Country: "IL", Region: "Tel Aviv District", City: "Tel Aviv"}
	if got != want {
		t.Fatalf("Lookup = %+v, want %+v", got, want)
	}
	if IPToCountry(t.Context(), "203.0.113.7") != "IL" {
		t.Fatal("IPToCountry should give the country")
	}
	if Lookup("not-an-ip") != (Location{}) {
		t.Fatal("a malformed address resolves to nothing")
	}
}

func TestLookupCountryDBHasNoCity(t *testing.T) {
	use(t, "GeoLite2-Country", telAviv()) // even if a record carried a city, a Country DB is country-only
	if got := Lookup("203.0.113.7"); got != (Location{Country: "IL"}) {
		t.Fatalf("Lookup = %+v, want country only", got)
	}
}

func TestGeoCityOff(t *testing.T) {
	t.Setenv("GEO_CITY", "off")
	use(t, "DBIP-City-Lite", telAviv())
	if got := Lookup("203.0.113.7"); got != (Location{Country: "IL"}) {
		t.Fatalf("GEO_CITY=off: Lookup = %+v, want country only", got)
	}
	st := Status()
	if !st.HasCities || st.City || !st.CityDisabled || st.Vendor != "dbip" {
		t.Fatalf("Status = %+v", st)
	}
}

func TestNoDatabase(t *testing.T) {
	prev := cur.Load()
	cur.Store(nil)
	t.Cleanup(func() { cur.Store(prev) })
	if Lookup("203.0.113.7") != (Location{}) || Status().Loaded {
		t.Fatal("without a database nothing resolves")
	}
}

func TestDescribe(t *testing.T) {
	for _, c := range []struct {
		typ, vendor string
		cities      bool
	}{
		{"GeoLite2-City", "maxmind", true},
		{"GeoLite2-Country", "maxmind", false},
		{"GeoIP2-City", "maxmind", true},
		{"DBIP-City-Lite", "dbip", true},
		{"DBIP-Country-Lite", "dbip", false},
		{"DBIP-Location (compat=City)", "dbip", true},
	} {
		got := describe("x", c.typ, time.Time{})
		if got.Vendor != c.vendor || got.HasCities != c.cities || got.City != c.cities {
			t.Errorf("describe(%q) = %+v", c.typ, got)
		}
	}
}

func TestPathDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GEOIP_DB", "")
	t.Setenv("GEOIP_DIR", dir)
	if Path() != "" {
		t.Fatal("no file: no path")
	}
	country := filepath.Join(dir, "GeoLite2-Country.mmdb")
	if err := os.WriteFile(country, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Path() != country {
		t.Fatalf("Path = %q, want the Country file", Path())
	}
	city := filepath.Join(dir, "dbip-city-lite.mmdb")
	if err := os.WriteFile(city, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if Path() != city {
		t.Fatalf("Path = %q, want a City file before a Country one", Path())
	}
	t.Setenv("GEOIP_DB", "/explicit.mmdb")
	if Path() != "/explicit.mmdb" {
		t.Fatal("GEOIP_DB wins")
	}
}

// TestReload: a replaced file is loaded, the old database is closed after the grace period, and a file
// that fails to open keeps the current one.
func TestReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GeoLite2-City.mmdb")
	t.Setenv("GEOIP_DB", path)
	prevOpen, prevGrace, prev := openDB, closeGrace, cur.Load()
	t.Cleanup(func() { openDB, closeGrace = prevOpen, prevGrace; cur.Store(prev) })
	closeGrace = 10 * time.Millisecond
	cur.Store(nil)

	var opened []*fakeDB
	openDB = func(p string) (reader, string, time.Time, error) {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, "", time.Time{}, err
		}
		if string(b) == "corrupt" {
			return nil, "", time.Time{}, errors.New("invalid MaxMind DB file")
		}
		rec := telAviv()
		rec.Country.IsoCode = string(b)
		f := &fakeDB{rec: rec}
		opened = append(opened, f)
		return f, "GeoLite2-City", time.Now(), nil
	}

	if err := load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v, want ErrNotFound", err)
	}
	write := func(s string, mod time.Time) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now().Add(-time.Hour)
	write("DE", t0)
	if err := load(); err != nil {
		t.Fatal(err)
	}
	if Lookup("198.51.100.1").Country != "DE" {
		t.Fatal("first version not loaded")
	}
	if err := load(); err != nil || len(opened) != 1 {
		t.Fatalf("an unchanged file is not opened again (opened %d)", len(opened))
	}

	write("FR", t0.Add(time.Minute))
	if err := load(); err != nil {
		t.Fatal(err)
	}
	if Lookup("198.51.100.1").Country != "FR" {
		t.Fatal("new version not loaded")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !opened[0].closed.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !opened[0].closed.Load() {
		t.Fatal("the replaced database should be closed after the grace period")
	}

	write("corrupt", t0.Add(2*time.Minute))
	if err := load(); err == nil {
		t.Fatal("a corrupt file should fail to load")
	}
	if Lookup("198.51.100.1").Country != "FR" {
		t.Fatal("a failed reload keeps the current database")
	}
}

func TestReloadInterval(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 5 * time.Minute, "off": 0, "0": 0, "1h": time.Hour} {
		t.Setenv("GEOIP_RELOAD", v)
		if got, err := ReloadInterval(); err != nil || got != want {
			t.Errorf("GEOIP_RELOAD=%q: %v, %v", v, got, err)
		}
	}
	t.Setenv("GEOIP_RELOAD", "soon")
	if _, err := ReloadInterval(); err == nil {
		t.Error("a bad value is an error")
	}
}
