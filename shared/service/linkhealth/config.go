package linkhealth

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/lnk.by/shared/service/settings"
)

// Config is the checker's per-node configuration (env vars, docs/LINK_HEALTH.md "Configuration").
type Config struct {
	Enabled           bool          // HEALTH_CHECKS (on)
	Tick              time.Duration // HEALTH_TICK (15s)
	Batch             int           // HEALTH_BATCH (200)
	Concurrency       int           // HEALTH_CONCURRENCY (32)
	HostSpacing       time.Duration // HEALTH_HOST_SPACING (1s)
	Timeout           time.Duration // HEALTH_TIMEOUT (10s)
	Thresholds        Thresholds    // HEALTH_FAIL_THRESHOLD (3), HEALTH_RECOVER_THRESHOLD (2), HEALTH_RETRY_SECONDS (60)
	ReconcileInterval time.Duration // HEALTH_RECONCILE_INTERVAL (5m)
}

// DefaultConfig is the configuration with every env var unset.
func DefaultConfig() Config {
	return Config{
		Enabled: true, Tick: 15 * time.Second, Batch: 200, Concurrency: 32, HostSpacing: time.Second, Timeout: 10 * time.Second,
		Thresholds:        Thresholds{Fail: 3, Recover: 2, Retry: time.Minute},
		ReconcileInterval: 5 * time.Minute,
	}
}

// ConfigFromEnv reads the HEALTH_* env vars over DefaultConfig.
func ConfigFromEnv() (Config, error) {
	return configFrom(os.Getenv)
}

func configFrom(get func(string) string) (Config, error) {
	c := DefaultConfig()
	switch v := get("HEALTH_CHECKS"); v {
	case "", "on", "true", "1":
	case "off", "false", "0":
		c.Enabled = false
	default:
		return c, fmt.Errorf("HEALTH_CHECKS must be on or off: %q", v)
	}
	durs := []struct {
		name string
		dst  *time.Duration
		min  time.Duration
	}{
		{"HEALTH_TICK", &c.Tick, time.Second},
		{"HEALTH_HOST_SPACING", &c.HostSpacing, 0},
		{"HEALTH_TIMEOUT", &c.Timeout, time.Second},
		{"HEALTH_RECONCILE_INTERVAL", &c.ReconcileInterval, time.Second},
	}
	for _, d := range durs {
		if v := get(d.name); v != "" {
			x, err := time.ParseDuration(v)
			if err != nil || x < d.min {
				return c, fmt.Errorf("%s must be a duration of at least %s: %q", d.name, d.min, v)
			}
			*d.dst = x
		}
	}
	ints := []struct {
		name string
		dst  *int
	}{
		{"HEALTH_BATCH", &c.Batch},
		{"HEALTH_CONCURRENCY", &c.Concurrency},
		{"HEALTH_FAIL_THRESHOLD", &c.Thresholds.Fail},
		{"HEALTH_RECOVER_THRESHOLD", &c.Thresholds.Recover},
	}
	for _, i := range ints {
		if v := get(i.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return c, fmt.Errorf("%s must be a positive number: %q", i.name, v)
			}
			*i.dst = n
		}
	}
	if v := get("HEALTH_RETRY_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return c, fmt.Errorf("HEALTH_RETRY_SECONDS must be a positive number: %q", v)
		}
		c.Thresholds.Retry = time.Duration(n) * time.Second
	}
	return c, nil
}

// Rules are the platform settings of shared monitoring and URL checks (System settings).
type Rules struct {
	ShareMinOrgs  int           // health.share_min_orgs: organizations linking to a host for a gift (3)
	HouseMinOrgs  int           // health.house_min_orgs: organizations linking to a host to keep it on the house (5)
	HouseInterval time.Duration // health.house_interval_minutes (60)
	URLFactor     int           // health.url_interval_factor: URL checks every N × the host interval (4)
	URLCapPerHost int           // health.url_cap_per_host: URL checks of one host per round (20)
}

// RulesFromSettings reads the rules (a value of 0 or unset takes the default).
func RulesFromSettings(ctx context.Context) Rules {
	get := func(key string, def int) int {
		if n, ok := settings.Int(ctx, key); ok && n > 0 {
			return n
		}
		return def
	}
	return Rules{
		ShareMinOrgs:  get(settings.KeyHealthShareMinOrgs, 3),
		HouseMinOrgs:  get(settings.KeyHealthHouseMinOrgs, 5),
		HouseInterval: time.Duration(get(settings.KeyHealthHouseInterval, 60)) * time.Minute,
		URLFactor:     get(settings.KeyHealthURLFactor, 4),
		URLCapPerHost: get(settings.KeyHealthURLCap, 20),
	}
}
