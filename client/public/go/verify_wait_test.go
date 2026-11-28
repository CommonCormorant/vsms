package main

import (
	"testing"
	"time"
)

// After a fresh verify the first dial must land in a later
// wall-clock second than the server's INSERT, or the server's
// second-precision last_seen_at makes the UPDATE a no-op and the
// brand-new session reads as invalid (401). The wait must
// therefore always cross a second boundary.
func TestWaitForFreshSessionCrossesSecondBoundary(t *testing.T) {
	before := time.Now()
	waitForFreshSession()
	after := time.Now()
	if after.Sub(before) < time.Second {
		t.Fatalf("waited %v, want at least 1s", after.Sub(before))
	}
	if after.Unix() == before.Unix() {
		t.Fatalf("wait did not cross a second boundary: %v -> %v", before, after)
	}
}
