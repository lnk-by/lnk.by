// Package maxmind looks up a visitor's location in a local MMDB database (docs/ANALYTICS.md, "Cities"):
// MaxMind GeoLite2 / GeoIP2 (City or Country) or DB-IP Lite (City or Country). One database answers both
// the country and, when it has them, the city and region. Nothing leaves the process: no lookup calls an
// external service.
//
// Configuration:
//
//	GEOIP_DB       path of the .mmdb file. Unset: the first of DefaultFiles found in GEOIP_DIR.
//	GEOIP_DIR      where to look for DefaultFiles; unset: the working directory, then ./geoip.
//	GEO_CITY       on | off (default on). off keeps country-only lookups even with a City database.
//	GEOIP_RELOAD   how often Watch checks the file for a new version (a Go duration, default 5m; off).
//	GEOIP_VENDOR   maxmind | dbip: whose data a process that doesn't load the database shows the
//	               attribution of (the AWS API lambda); default maxmind.
//
// A missing database is not fatal: lookups return an empty Location and clicks are stored as UNKNOWN.
package maxmind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oschwald/geoip2-golang"
)

// DefaultFiles are the database file names looked for when GEOIP_DB is unset, best first: a City database
// (MaxMind, then DB-IP) before a Country one. They are the names scripts/geoip-download.sh writes.
var DefaultFiles = []string{"GeoLite2-City.mmdb", "dbip-city-lite.mmdb", "GeoLite2-Country.mmdb", "dbip-country-lite.mmdb"}

// Location is what a lookup resolves: the ISO-3166 alpha-2 country, and with a City database the region
// (first-level subdivision) and the city, English names. Coordinates are never read out.
type Location struct {
	Country string
	Region  string
	City    string
}

// Info describes the loaded database, for System settings and the analytics UI ("why are there no cities").
type Info struct {
	// Resolver: this process resolves click locations itself (it called Init). False in a process that
	// only reads statistics, like the AWS API lambda (the stats-record lambda owns the database there):
	// then nothing is known about the database, and Vendor comes from GEOIP_VENDOR (default maxmind).
	Resolver bool `json:"resolver"`
	Loaded   bool `json:"loaded"`
	Path   string `json:"path,omitempty"`
	// Type is the database's own metadata type, e.g. GeoLite2-City or DBIP-City-Lite.
	Type string `json:"type,omitempty"`
	// Vendor is maxmind or dbip (from Type), for the attribution the licence asks for.
	Vendor string `json:"vendor,omitempty"`
	// Built is when the vendor built the database.
	Built *time.Time `json:"built,omitempty"`
	// HasCities: the database carries cities (a City database).
	HasCities bool `json:"hasCities"`
	// City: cities are looked up (HasCities and GEO_CITY is not off).
	City bool `json:"city"`
	// CityDisabled: GEO_CITY=off.
	CityDisabled bool `json:"cityDisabled,omitempty"`
}

// reader is the part of *geoip2.Reader lookups use, so tests can put a fake behind it.
type reader interface {
	City(ip net.IP) (*geoip2.City, error)
	Close() error
}

type state struct {
	r    reader
	info Info
	mod  time.Time
	size int64
}

var (
	cur      atomic.Pointer[state]
	loadMu   sync.Mutex // serializes loads (Init, Watch)
	initOnce sync.Once
	initErr  error
	inited   atomic.Bool
)

// openDB opens a database file; a variable so tests can open fakes.
var openDB = func(path string) (reader, string, time.Time, error) {
	r, err := geoip2.Open(path)
	if err != nil {
		return nil, "", time.Time{}, err
	}
	return r, r.Metadata().DatabaseType, time.Unix(int64(r.Metadata().BuildEpoch), 0).UTC(), nil
}

// closeGrace is how long a replaced database stays open: lookups that already hold it finish first
// (a lookup takes microseconds; the file is memory-mapped, so it must not be unmapped under a reader).
var closeGrace = time.Minute

// ErrNotFound: no database file was found.
var ErrNotFound = errors.New("geoip database file not found")

// Init loads the database once. Later calls return the first result; Watch picks up a file that appears
// or changes later.
func Init() error {
	initOnce.Do(func() { inited.Store(true); initErr = load() })
	return initErr
}

// Path is the database file in use, or the one that would be used: GEOIP_DB, else the first of
// DefaultFiles that exists ("" when none does).
func Path() string {
	if p := strings.TrimSpace(os.Getenv("GEOIP_DB")); p != "" {
		return p
	}
	dirs := []string{".", "geoip"}
	if d := strings.TrimSpace(os.Getenv("GEOIP_DIR")); d != "" {
		dirs = []string{d}
	}
	for _, d := range dirs {
		for _, f := range DefaultFiles {
			p := filepath.Join(d, f)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	return ""
}

// load opens Path() and makes it current when it differs from the loaded one (path, size or time).
func load() error {
	loadMu.Lock()
	defer loadMu.Unlock()
	path := Path()
	if path == "" {
		return ErrNotFound
	}
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return err
	}
	if old := cur.Load(); old != nil && old.info.Path == path && old.mod.Equal(st.ModTime()) && old.size == st.Size() {
		return nil
	}
	r, dbType, built, err := openDB(path)
	if err != nil {
		return fmt.Errorf("failed to open geoip database %s: %w", path, err)
	}
	info := describe(path, dbType, built)
	swap(&state{r: r, info: info, mod: st.ModTime(), size: st.Size()})
	slog.Info("geoip database loaded", "path", path, "type", dbType, "built", built.Format(time.DateOnly), "city", info.City)
	return nil
}

// swap makes s current and closes the previous database after closeGrace.
func swap(s *state) {
	if old := cur.Swap(s); old != nil && old.r != nil {
		r := old.r
		time.AfterFunc(closeGrace, func() { _ = r.Close() })
	}
}

func describe(path, dbType string, built time.Time) Info {
	t := strings.ToLower(dbType)
	info := Info{Loaded: true, Path: path, Type: dbType, CityDisabled: !cityEnabled()}
	if !built.IsZero() && built.Unix() > 0 {
		info.Built = &built
	}
	switch {
	case strings.HasPrefix(t, "dbip"):
		info.Vendor = "dbip"
	case strings.HasPrefix(t, "geolite") || strings.HasPrefix(t, "geoip"):
		info.Vendor = "maxmind"
	}
	info.HasCities = strings.Contains(t, "city") || strings.Contains(t, "enterprise") || strings.Contains(t, "location")
	info.City = info.HasCities && !info.CityDisabled
	return info
}

// cityEnabled reads GEO_CITY: anything but off / false / no / 0 is on.
func cityEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("GEO_CITY"))) {
	case "off", "false", "no", "0":
		return false
	}
	return true
}

// CityEnabled reports whether city collection is allowed by configuration (GEO_CITY), whatever the
// database: an edge city header is honoured only then.
func CityEnabled() bool { return cityEnabled() }

// Status describes the database in use (Loaded=false when none is).
func Status() Info {
	if s := cur.Load(); s != nil {
		info := s.info
		info.Resolver = true
		return info
	}
	info := Info{Resolver: inited.Load(), CityDisabled: !cityEnabled()}
	if !info.Resolver {
		info.Vendor = "maxmind"
		if v := strings.ToLower(strings.TrimSpace(os.Getenv("GEOIP_VENDOR"))); v == "dbip" {
			info.Vendor = v
		}
	}
	return info
}

// Lookup resolves ip. An unknown address, a missing database or a lookup error give an empty Location;
// the region and city only with a City database and GEO_CITY on.
func Lookup(ip string) Location {
	s := cur.Load()
	if s == nil || s.r == nil {
		return Location{}
	}
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return Location{}
	}
	rec, err := s.r.City(parsed)
	if err != nil || rec == nil {
		return Location{}
	}
	loc := Location{Country: strings.ToUpper(rec.Country.IsoCode)}
	if loc.Country == "" || !s.info.City {
		return loc
	}
	if city := rec.City.Names["en"]; city != "" {
		loc.City = city
		if len(rec.Subdivisions) > 0 {
			loc.Region = rec.Subdivisions[0].Names["en"]
		}
	}
	return loc
}

// IPToCountry is the ISO-3166 alpha-2 country of ip, "" when unknown.
func IPToCountry(_ context.Context, ip string) string { return Lookup(ip).Country }

// ReloadInterval reads GEOIP_RELOAD (default 5m; off / 0 disables).
func ReloadInterval() (time.Duration, error) {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("GEOIP_RELOAD")))
	switch v {
	case "":
		return 5 * time.Minute, nil
	case "off", "0":
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("GEOIP_RELOAD: want a duration like 5m or off, got %q", v)
	}
	return d, nil
}

// Watch checks the database file every interval and loads a new version (another size or modification
// time, or a file that appears), e.g. after scripts/geoip-download.sh replaced it. A failed load keeps the
// current database. Runs until ctx is done. For the standalone server; a Lambda is redeployed instead.
func Watch(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := load(); err != nil && !errors.Is(err, ErrNotFound) {
				slog.Warn("geoip database reload failed; keeping the current one", "error", err)
			}
		}
	}
}
