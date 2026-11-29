package commands

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestAssetArrivalsDropElapsedSlots(t *testing.T) {
	start := time.Now().Add(-2 * time.Second)
	plan := AssetArrivalPlan(1, 2, 2, time.Second)
	plan.dropElapsedSlots = true
	var calls atomic.Int32
	results, err := DriveAssetArrivals(t.Context(), start, plan, func(context.Context, int, time.Time) error {
		calls.Add(1)
		return nil
	})
	if err != nil || calls.Load() != 0 || len(results) != plan.Requests {
		t.Fatalf("elapsed slots initiated callbacks: results=%+v calls=%d err=%v", results, calls.Load(), err)
	}
	for i, result := range results {
		if !result.Dropped || result.Err != nil || result.Latency != 0 {
			t.Fatalf("elapsed slot %d was not classified as dropped: %+v", i, result)
		}
	}
}

func TestAssetArrivalsIncludeSchedulingDelayInQueryLatency(t *testing.T) {
	start := time.Now().Add(-2 * time.Second)
	plan := AssetArrivalPlan(1, 1, 1, time.Second)
	var calls atomic.Int32
	results, err := DriveAssetArrivals(t.Context(), start, plan, func(context.Context, int, time.Time) error {
		calls.Add(1)
		return nil
	})
	if err != nil || calls.Load() != 1 || len(results) != 1 {
		t.Fatalf("read workload did not record its scheduled arrival: results=%+v calls=%d err=%v", results, calls.Load(), err)
	}
	if got := results[0]; got.Dropped || got.Err != nil || got.Latency < 2*time.Second {
		t.Fatalf("read latency did not include the scheduling delay: %+v", got)
	}
}
