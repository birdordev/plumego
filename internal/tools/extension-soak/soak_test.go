// Package soak exercises extension lifecycles together in an isolated test process.
package soak

import (
	"context"
	"flag"
	"fmt"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/ai/distributed"
	"github.com/birdordev/plumego/x/ai/sse"
	"github.com/birdordev/plumego/x/gateway"
	"github.com/birdordev/plumego/x/messaging/scheduler"
)

var duration = flag.Duration("soak", 0, "minimum duration of extension lifecycle churn")

type subscriptions struct {
	distributed.TaskQueue
	active []context.Context
}

func (q *subscriptions) Subscribe(ctx context.Context, _ string, _ distributed.TaskHandler) error {
	q.active = append(q.active, ctx)
	return nil
}

func cycle(ctx context.Context) error {
	q := &subscriptions{}
	pool := distributed.NewWorkerPool(q, nil, distributed.PoolConfig{WorkerCount: 1})
	if err := pool.Start(ctx); err != nil {
		return err
	}
	if err := pool.Scale(ctx, 4); err != nil {
		return err
	}
	if err := pool.Scale(ctx, 1); err != nil {
		return err
	}
	if err := pool.Stop(ctx); err != nil {
		return err
	}
	for _, sub := range q.active {
		if sub.Err() == nil {
			return fmt.Errorf("subscription survived stop")
		}
	}

	backends, err := gateway.NewBackendPool(nil)
	if err != nil {
		return err
	}
	health := gateway.NewHealthChecker(backends, &gateway.HealthCheckConfig{Interval: time.Hour})
	health.Start()
	defer health.Stop()
	stream, err := sse.NewStream(ctx, httptest.NewRecorder())
	if err != nil {
		return err
	}
	for i := range 16 {
		stream.SetKeepAliveInterval(time.Duration(i) * time.Second)
	}
	if err := stream.SendData("ready"); err != nil {
		return err
	}
	if err := stream.Close(); err != nil {
		return err
	}
	return schedule(ctx)
}

func schedule(ctx context.Context) error {
	store := scheduler.NewMemoryStore()
	s := scheduler.New(scheduler.WithWorkers(1), scheduler.WithRequiredStore(store))
	s.Start()
	payload := make([]byte, 16<<10)
	task := func(context.Context) error { runtime.KeepAlive(payload); return nil }
	_, err := s.Delay("cycle", time.Hour, task, scheduler.WithTaskName("work"))
	if err != nil {
		return err
	}
	if !s.Cancel("cycle") || s.PruneTerminalJobs(0) != 1 {
		return fmt.Errorf("job retained after cancellation")
	}
	if err := s.Stop(ctx); err != nil {
		return err
	}
	if jobs, err := store.List(); err != nil || len(jobs) != 0 {
		return fmt.Errorf("stored jobs after stop: %d (%v)", len(jobs), err)
	}
	return nil
}

type sample struct {
	heap       uint64
	goroutines int
}

func measure() sample {
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return sample{stats.HeapAlloc, runtime.NumGoroutine()}
}

func TestExtensionLifecycle(t *testing.T) {
	if *duration < 0 {
		t.Fatal("negative soak duration")
	}
	run := func() {
		if err := cycle(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for range 16 {
		run()
	}
	base := measure()
	start := time.Now()
	next := start.Add(5 * time.Second)
	for n := 1; ; n++ {
		run()
		if n%32 != 0 {
			continue
		}
		done := time.Since(start) >= *duration
		if !done && time.Now().Before(next) {
			continue
		}
		now := measure()
		t.Logf("cycles=%d elapsed=%s heap_bytes=%d baseline_bytes=%d goroutines=%d baseline_goroutines=%d", n, time.Since(start).Round(time.Millisecond), now.heap, base.heap, now.goroutines, base.goroutines)
		if now.goroutines > base.goroutines+2 || now.heap > base.heap+(4<<20) {
			t.Fatal("post-GC lifecycle budget exceeded")
		}
		if done {
			return
		}
		next = time.Now().Add(5 * time.Second)
	}
}
