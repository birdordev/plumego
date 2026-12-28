package distributed

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestHealthStopCancelsActiveProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		node := NewNode("active", managedCache(t))
		hc := NewHealthChecker(&HealthCheckerConfig{
			CheckInterval: time.Second, CheckTimeout: time.Hour,
			Probe: func(ctx context.Context, _ CacheNode) error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			},
			FailureCallback: func(string, error) { t.Error("shutdown reported as node failure") },
		})
		if err := hc.AddNode(node); err != nil {
			t.Fatal(err)
		}
		hc.Start()
		<-entered
		start := time.Now()
		hc.Stop()
		if time.Since(start) != 0 || !node.IsHealthy() {
			t.Fatal("stop waited for timeout or changed health")
		}
	})
}

func TestHealthConcurrentStartStop(t *testing.T) {
	for range 20 {
		hc := NewHealthChecker(nil)
		var group sync.WaitGroup
		for range 4 {
			group.Go(hc.Start)
			group.Go(hc.Stop)
		}
		group.Wait()
		hc.Start()
		hc.Stop()
		if hc.ctx.Err() == nil {
			t.Fatal("terminal stop not observed")
		}
	}
}

func TestHealthProbePanicIsolated(t *testing.T) {
	node := NewNode("bad", managedCache(t))
	var reported error
	hc := NewHealthChecker(&HealthCheckerConfig{
		Probe:           func(context.Context, CacheNode) error { panic("private details") },
		FailureCallback: func(_ string, err error) { reported = err },
	})
	defer hc.Stop()
	hc.checkNode(node)
	if node.IsHealthy() || reported == nil || strings.Contains(reported.Error(), "private") {
		t.Fatalf("unsafe probe result: %v", reported)
	}
}
