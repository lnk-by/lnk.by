// Package scripts_test runs the repository's shell scripts (scripts/) against fakes: no network, no system
// changes. Skipped where bash or the tools a script needs are missing.
package scripts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lnk.by/shared/test/mmdb"
)

// fakeCurl stands in for curl on PATH. geoip-download.sh passes the URL, the output file and the credentials
// in a curl config on stdin; the fake logs the URL, the user and its own arguments, and "downloads" the
// fixture stored under the URL's hash in FAKE_CURL_DIR (exit 22, curl's HTTP error, when there is none).
const fakeCurl = `#!/usr/bin/env bash
cfg=$(cat)
url=$(sed -n 's/^url = "\(.*\)"$/\1/p' <<<"$cfg")
out=$(sed -n 's/^output = "\(.*\)"$/\1/p' <<<"$cfg")
user=$(sed -n 's/^user = "\(.*\)"$/\1/p' <<<"$cfg")
echo "$url|$user|$*" >> "$FAKE_CURL_LOG"
f="$FAKE_CURL_DIR/$(printf %s "$url" | sha256sum | cut -c1-16)"
[[ -f "$f" ]] || exit 22
cp "$f" "$out"
`

type harness struct {
	t        *testing.T
	script   string
	dir      string // --dir
	fixtures string
	log      string
	path     string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("bash script")
	}
	for _, tool := range []string{"bash", "gzip", "tar", "sha256sum", "sed", "cmp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..")
	h := &harness{t: t, script: filepath.Join(root, "scripts", "geoip-download.sh"), dir: filepath.Join(t.TempDir(), "geo"),
		fixtures: t.TempDir()}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte(fakeCurl), 0o755))
	h.log = filepath.Join(t.TempDir(), "curl.log")
	h.path = bin + string(os.PathListSeparator) + os.Getenv("PATH")
	return h
}

// serve makes url answer with body.
func (h *harness) serve(url string, body []byte) {
	sum := sha256.Sum256([]byte(url))
	require.NoError(h.t, os.WriteFile(filepath.Join(h.fixtures, hex.EncodeToString(sum[:])[:16]), body, 0o600))
}

// run runs the script with args and extra environment; it returns the combined output and the exit code.
func (h *harness) run(env []string, args ...string) (string, int) {
	h.t.Helper()
	cmd := exec.Command("bash", append([]string{h.script}, args...)...)
	cmd.Env = append([]string{"PATH=" + h.path, "HOME=" + h.t.TempDir(), "FAKE_CURL_DIR=" + h.fixtures, "FAKE_CURL_LOG=" + h.log}, env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else {
		require.NoError(h.t, err)
	}
	return string(out), code
}

// fetched lists the curl calls so far: "url|user|args".
func (h *harness) fetched() []string {
	b, err := os.ReadFile(h.log)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(h.t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// entries lists what is in --dir (the script's temporary directory must never be among them).
func (h *harness) entries() []string {
	es, err := os.ReadDir(h.dir)
	require.NoError(h.t, err)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func database(t *testing.T, dbType string) []byte {
	t.Helper()
	b, err := mmdb.Build(dbType, time.Now(), mmdb.Record{Network: "203.0.113.0/24", Country: "IL", City: "Tel Aviv"})
	require.NoError(t, err)
	return b
}

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, err := w.Write(b)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return out.Bytes()
}

// maxmindArchive is a GeoLite2 release archive: GeoLite2-City_20261230/GeoLite2-City.mmdb and a licence file.
func maxmindArchive(t *testing.T, edition string, db []byte) []byte {
	t.Helper()
	var tb bytes.Buffer
	w := tar.NewWriter(&tb)
	for name, body := range map[string][]byte{edition + "_20261230/LICENSE.txt": []byte("GeoLite EULA"), edition + "_20261230/" + edition + ".mmdb": db} {
		require.NoError(t, w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}))
		_, err := w.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return gz(t, tb.Bytes())
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func months() (string, string) {
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return now.Format("2006-01"), first.AddDate(0, 0, -1).Format("2006-01")
}

func TestGeoIPDownloadArguments(t *testing.T) {
	h := newHarness(t)
	out, code := h.run(nil, "--help")
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "Usage:")
	assert.Contains(t, out, "--source")
	assert.NotContains(t, out, "set -euo", "the help stops before the code")

	for _, c := range []struct {
		args []string
		env  []string
		msg  string
	}{
		{[]string{"--bogus"}, nil, "unknown argument --bogus"},
		{[]string{"--edition", "street"}, nil, "--edition must be city or country"},
		{[]string{"--edition"}, nil, "--edition needs a value"},
		{[]string{"--dir"}, nil, "--dir needs a value"},
		{[]string{"--source", "ipinfo"}, nil, "--source must be maxmind or dbip"},
		{[]string{"--source", "maxmind"}, nil, "MAXMIND_LICENSE_KEY is required"},
	} {
		out, code := h.run(c.env, c.args...)
		assert.Equal(t, 1, code, "%v", c.args)
		assert.Contains(t, out, c.msg, "%v", c.args)
	}
	assert.Empty(t, h.fetched(), "nothing is downloaded on a usage error")
}

func TestGeoIPDownloadDBIP(t *testing.T) {
	h := newHarness(t)
	this, prev := months()
	db := database(t, "DBIP-City-Lite")
	// this month's release isn't published yet: last month's is installed
	h.serve("https://download.db-ip.com/free/dbip-city-lite-"+prev+".mmdb.gz", gz(t, db))

	out, code := h.run(nil, "--dir", h.dir) // no MAXMIND_LICENSE_KEY: DB-IP by default
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "installed "+h.dir+"/dbip-city-lite.mmdb")
	assert.Contains(t, out, "IP Geolocation by DB-IP")
	got, err := os.ReadFile(filepath.Join(h.dir, "dbip-city-lite.mmdb"))
	require.NoError(t, err)
	assert.Equal(t, db, got)
	st, err := os.Stat(filepath.Join(h.dir, "dbip-city-lite.mmdb"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm(), "readable by the server's user")
	stamp, err := os.ReadFile(filepath.Join(h.dir, ".dbip-city-lite.month"))
	require.NoError(t, err)
	assert.Equal(t, prev+"\n", string(stamp))
	assert.ElementsMatch(t, []string{"dbip-city-lite.mmdb", ".dbip-city-lite.month"}, h.entries(), "no temporary files left")
	calls := h.fetched()
	require.Len(t, calls, 2)
	assert.True(t, strings.HasPrefix(calls[0], "https://download.db-ip.com/free/dbip-city-lite-"+this+".mmdb.gz||"), calls[0])
	assert.Contains(t, calls[0], "--config -")

	// re-run: this month still missing, last month's already installed: no download
	out, code = h.run(nil, "--dir", h.dir)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "up to date")
	assert.Len(t, h.fetched(), 3, "only this month's release was tried")

	// this month's release appears: installed over the old one
	h.serve("https://download.db-ip.com/free/dbip-city-lite-"+this+".mmdb.gz", gz(t, database(t, "DBIP-City-Lite")))
	out, code = h.run(nil, "--dir", h.dir)
	require.Equal(t, 0, code, out)
	stamp, _ = os.ReadFile(filepath.Join(h.dir, ".dbip-city-lite.month"))
	assert.Equal(t, this+"\n", string(stamp))
}

func TestGeoIPDownloadDBIPCountryAndFailures(t *testing.T) {
	h := newHarness(t)
	this, prev := months()
	url := "https://download.db-ip.com/free/dbip-country-lite-" + this + ".mmdb.gz"

	out, code := h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "could not download dbip-country-lite (tried "+this+" "+prev+")")

	h.serve(url, []byte("<html>not gzip</html>"))
	out, code = h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "corrupt archive, nothing installed")

	h.serve(url, gz(t, []byte("a text file, not a database")))
	out, code = h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "not an MMDB database")

	h.serve(url, gz(t, nil))
	out, code = h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "the downloaded database is empty")
	assert.Empty(t, h.entries(), "a failed download leaves nothing behind")

	db := database(t, "DBIP-Country-Lite")
	h.serve(url, gz(t, db))
	out, code = h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	require.Equal(t, 0, code, out)
	assert.FileExists(t, filepath.Join(h.dir, "dbip-country-lite.mmdb"))

	// a broken release later keeps the installed database
	require.NoError(t, os.Remove(filepath.Join(h.dir, ".dbip-country-lite.month")))
	h.serve(url, gz(t, []byte("broken")))
	_, code = h.run(nil, "--source", "dbip", "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	got, _ := os.ReadFile(filepath.Join(h.dir, "dbip-country-lite.mmdb"))
	assert.Equal(t, db, got)
}

func TestGeoIPDownloadMaxMind(t *testing.T) {
	h := newHarness(t)
	const key = "s3cr3t-licence-key"
	base := "https://download.maxmind.com/app/geoip_download?edition_id=GeoLite2-City&license_key=" + key + "&suffix="
	db := database(t, "GeoLite2-City")
	archive := maxmindArchive(t, "GeoLite2-City", db)
	h.serve(base+"tar.gz.sha256", []byte(sha(archive)+"  GeoLite2-City_20261230.tar.gz\n"))
	h.serve(base+"tar.gz", archive)
	env := []string{"MAXMIND_LICENSE_KEY=" + key}

	out, code := h.run(env, "--dir", h.dir) // the key set: MaxMind by default
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "installed "+h.dir+"/GeoLite2-City.mmdb")
	assert.Contains(t, out, "not redistributable")
	assert.NotContains(t, out, key, "the licence key never appears in the output")
	got, err := os.ReadFile(filepath.Join(h.dir, "GeoLite2-City.mmdb"))
	require.NoError(t, err)
	assert.Equal(t, db, got)
	assert.ElementsMatch(t, []string{"GeoLite2-City.mmdb", ".GeoLite2-City.tar.gz.sha256"}, h.entries())
	for _, c := range h.fetched() {
		args := c[strings.LastIndex(c, "|")+1:]
		assert.NotContains(t, args, key, "the licence key is not on curl's command line")
	}

	// re-run with the same release: only the checksum is fetched
	out, code = h.run(env, "--dir", h.dir)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "is up to date (GeoLite2-City)")
	assert.Len(t, h.fetched(), 3)

	// a new release whose archive doesn't match its checksum: nothing installed, the old database stays
	h.serve(base+"tar.gz.sha256", []byte(strings.Repeat("ab", 32)+"  GeoLite2-City_20261231.tar.gz\n"))
	out, code = h.run(env, "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "checksum mismatch, nothing installed")
	got, _ = os.ReadFile(filepath.Join(h.dir, "GeoLite2-City.mmdb"))
	assert.Equal(t, db, got)

	// an error page instead of a checksum
	h.serve(base+"tar.gz.sha256", []byte("Invalid license key\n"))
	out, code = h.run(env, "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "unexpected checksum file from MaxMind")
}

// TestGeoIPDownloadMaxMindAccount: with MAXMIND_ACCOUNT_ID the newer permalinks, the credentials as the
// curl user (not in the URL); --edition country picks the Country database.
func TestGeoIPDownloadMaxMindAccount(t *testing.T) {
	h := newHarness(t)
	base := "https://download.maxmind.com/geoip/databases/GeoLite2-Country/download?suffix="
	db := database(t, "GeoLite2-Country")
	archive := maxmindArchive(t, "GeoLite2-Country", db)
	h.serve(base+"tar.gz.sha256", []byte(sha(archive)+"  x.tar.gz\n"))
	h.serve(base+"tar.gz", archive)

	out, code := h.run([]string{"MAXMIND_LICENSE_KEY=k3y", "MAXMIND_ACCOUNT_ID=12345"}, "--source", "maxmind", "--edition", "country", "--dir", h.dir)
	require.Equal(t, 0, code, out)
	assert.FileExists(t, filepath.Join(h.dir, "GeoLite2-Country.mmdb"))
	for _, c := range h.fetched() {
		parts := strings.SplitN(c, "|", 3)
		assert.NotContains(t, parts[0], "k3y")
		assert.Equal(t, "12345:k3y", parts[1])
	}

	// an archive without the database
	other := maxmindArchive(t, "GeoLite2-ASN", db)
	h.serve(base+"tar.gz.sha256", []byte(sha(other)+"  x.tar.gz\n"))
	h.serve(base+"tar.gz", other)
	out, code = h.run([]string{"MAXMIND_LICENSE_KEY=k3y", "MAXMIND_ACCOUNT_ID=12345"}, "--edition", "country", "--dir", h.dir)
	assert.Equal(t, 1, code)
	assert.Contains(t, out, "GeoLite2-Country.mmdb not found in the archive")
}
