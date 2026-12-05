package commands

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceAssetArrivalsWaitAfterEarlyTimerWake(t *testing.T) {
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	at := time.Date(2026, 12, 5, 5, 30, 40, 471159000, time.UTC)
	delays := []time.Duration{time.Nanosecond, time.Nanosecond, 0}
	until := func(deadline time.Time) time.Duration {
		if !deadline.Equal(at) || len(delays) == 0 {
			t.Fatalf("调度器使用了错误或重复的到达时刻: %s", deadline)
		}
		delay := delays[0]
		delays = delays[1:]
		return delay
	}
	if err := waitForAssetArrival(t.Context(), timer, at, until); err != nil || len(delays) != 0 {
		t.Fatalf("计时器唤醒后仍早于计划时隙时须继续等待: 剩余测量=%d err=%v", len(delays), err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitForAssetArrival(ctx, timer, at, func(time.Time) time.Duration { return time.Hour }); !errors.Is(err, context.Canceled) {
		t.Fatalf("等待未来时隙时须响应取消: %v", err)
	}
}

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
