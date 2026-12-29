package main

import (
	"testing"
	"time"
)

// ALERTS_INTERVAL defaults to 15 minutes (docs/INBOX.md); "off" disables it; below a minute is refused.
func TestAlertsIntervalDefault(t *testing.T) {
	if every, err := alertsInterval(""); err != nil || every != 15*time.Minute {
		t.Fatalf("default: %v, %v", every, err)
	}
	if every, err := alertsInterval("1h"); err != nil || every != time.Hour {
		t.Fatalf("1h: %v, %v", every, err)
	}
	if every, err := alertsInterval("off"); err != nil || every != 0 {
		t.Fatalf("off: %v, %v", every, err)
	}
	if _, err := alertsInterval("30s"); err == nil {
		t.Fatal("30s accepted")
	}
}
