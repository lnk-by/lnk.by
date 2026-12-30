package main

import (
	"os"
	"path/filepath"
	"testing"
)

// loadEnv reads .env by default, the file ENV_FILE names instead, and nothing with ENV_FILE=off.
func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".env", "E2E_PROBE_DEFAULT=from-dotenv\n")
	write("other.env", "E2E_PROBE_OTHER=from-other\n")
	unset := func(k string) {
		t.Setenv(k, "") // restores the original value after the test
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	load := func(envFile string) {
		t.Helper()
		t.Setenv("ENV_FILE", envFile)
		if err := loadEnv(); err != nil {
			t.Fatalf("ENV_FILE=%q: %v", envFile, err)
		}
	}
	isSet := func(k string) bool { _, ok := os.LookupEnv(k); return ok }

	unset("E2E_PROBE_DEFAULT")
	unset("E2E_PROBE_OTHER")
	load("off")
	if isSet("E2E_PROBE_DEFAULT") {
		t.Error("ENV_FILE=off read .env")
	}
	load("other.env")
	if got := os.Getenv("E2E_PROBE_OTHER"); got != "from-other" {
		t.Errorf("ENV_FILE=other.env: E2E_PROBE_OTHER = %q", got)
	}
	if isSet("E2E_PROBE_DEFAULT") {
		t.Error("ENV_FILE=other.env also read .env")
	}
	load("")
	if got := os.Getenv("E2E_PROBE_DEFAULT"); got != "from-dotenv" {
		t.Errorf("default: E2E_PROBE_DEFAULT = %q", got)
	}
	load("missing.env") // a missing file is not an error, as for .env
}
