package main

import (
	"testing"
	"time"
)

func TestPreviewRefreshEnv(t *testing.T) {
	if n, err := previewRefreshBatch(""); err != nil || n != 50 {
		t.Fatalf("default batch: %d, %v", n, err)
	}
	if n, err := previewRefreshBatch("20"); err != nil || n != 20 {
		t.Fatalf("batch 20: %d, %v", n, err)
	}
	for _, bad := range []string{"0", "-3", "many"} {
		if _, err := previewRefreshBatch(bad); err == nil {
			t.Errorf("batch %q accepted", bad)
		}
	}
	if every, err := loopInterval("PREVIEW_REFRESH_INTERVAL", "", time.Hour, "1h"); err != nil || every != time.Hour {
		t.Fatalf("default interval: %v, %v", every, err)
	}
	if every, err := loopInterval("PREVIEW_REFRESH_INTERVAL", "off", time.Hour, "1h"); err != nil || every != 0 {
		t.Fatalf("off: %v, %v", every, err)
	}
}
