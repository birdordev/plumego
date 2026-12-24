//go:build linux || darwin

package executil

import (
	"context"
	"testing"
	"time"
)

func TestGateTimeoutStopsNestedWriter(t *testing.T) {
	start := time.Now()
	result, err := Run(context.Background(), Options{
		Name:    "sh",
		Args:    []string{"-c", "(sleep 1 && echo leaked) & echo ready; wait"},
		Timeout: 500 * time.Millisecond,
		Gate:    true,
	})
	if err == nil || !result.TimedOut || result.Stdout != "ready\n" {
		t.Fatalf("expected only output before cancellation, got %+v, err=%v", result, err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("gate did not return promptly: %v", elapsed)
	}
}
