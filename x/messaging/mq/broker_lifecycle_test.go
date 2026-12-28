package mq

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/x/messaging/pubsub"
)

func TestBrokerStartupFailureLeavesNoTrackers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MessageTTL = time.Hour
	cfg.EnablePersistence = true
	cfg.PersistencePath = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(cfg.PersistencePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ps := pubsub.New()
	defer func() { _ = ps.Close() }()
	var candidate *InProcBroker
	b, err := NewInProcBroker(ps, WithConfig(cfg), func(b *InProcBroker) { candidate = b })
	if b != nil || err == nil {
		t.Fatalf("unexpected startup result %v, %v", b, err)
	}
	if candidate.ttlTracker != nil {
		candidate.ttlTracker.close()
		t.Error("started TTL cleanup before opening persistence")
	}
	sub, err := ps.Subscribe(t.Context(), "still-owned", pubsub.SubOptions{BufferSize: 1})
	if err != nil {
		t.Fatalf("caller lost its broker: %v", err)
	}
	sub.Cancel()
}

func TestBrokerSubscriptionsFollowCallerLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.EnableAckSupport = true
		b, err := NewInProcBroker(nil, WithConfig(cfg))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = b.Close() }()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		opts := SubOptions{BufferSize: 1}
		one, err := b.Subscribe(ctx, "one", opts)
		if err != nil {
			t.Fatal(err)
		}
		ack, err := b.SubscribeWithAck(ctx, "ack", opts)
		if err != nil {
			t.Fatal(err)
		}
		batch, err := b.SubscribeBatch(ctx, []string{"a", "b"}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := b.HealthCheck().TotalSubs; got != 4 {
			t.Fatalf("before cancellation: %d subscribers", got)
		}
		cancel()
		synctest.Wait()
		for i, sub := range append(batch, one, ack) {
			select {
			case _, ok := <-sub.C():
				if ok {
					t.Errorf("subscription %d received unexpected message", i)
				}
			default:
				t.Errorf("subscription %d outlived its context", i)
			}
		}
		if got := b.HealthCheck().TotalSubs; got != 0 {
			t.Errorf("after cancellation: %d subscribers", got)
		}
	})
}

type panicObserver func(context.Context, string, string, time.Duration, error, bool)

func (f panicObserver) ObserveMQ(ctx context.Context, op, topic string, d time.Duration, err error, panicked bool) {
	f(ctx, op, topic, d, err, panicked)
}

func TestBrokerPanicIsolation(t *testing.T) {
	_, err := NewInProcBroker(nil, func(*InProcBroker) { panic("private option") })
	if !errors.Is(err, ErrRecoveredPanic) || strings.Contains(err.Error(), "private option") {
		t.Errorf("unsafe option failure: %v", err)
	}
	var ops []Operation
	observer := panicObserver(func(_ context.Context, op, _ string, _ time.Duration, err error, panicked bool) {
		if op == string(OpPublish) {
			if !panicked || !errors.Is(err, ErrRecoveredPanic) || strings.Contains(err.Error(), "boom") {
				t.Errorf("unexpected observer error: %v", err)
			}
			panic("observer")
		}
	})
	b, err := NewInProcBroker(panicPubSub{}, WithMetricsObserver(observer), WithPanicHandler(func(_ context.Context, op Operation, _ any) { ops = append(ops, op); panic("hook") }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	err = b.Publish(t.Context(), "work", Message{ID: "1"})
	if !errors.Is(err, ErrRecoveredPanic) || strings.Contains(err.Error(), "boom") {
		t.Errorf("unexpected publish error: %v", err)
	}
	snapshot := b.HealthCheck().Metrics
	if snapshot.LastPanicTime.IsZero() || snapshot.LastPanic != ErrRecoveredPanic.Error()+": "+string(OpMetrics) {
		t.Errorf("unexpected panic snapshot %+v", snapshot)
	}
	if len(ops) != 2 || ops[0] != OpPublish || ops[1] != OpMetrics {
		t.Fatalf("panic callbacks %v", ops)
	}
}

func TestBrokerConfigSnapshots(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ClusterNodes = []string{"initial"}
	b, err := NewInProcBroker(nil, WithConfig(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	cfg.ClusterNodes[0] = "mutated"
	if b.GetConfig().ClusterNodes[0] != "initial" {
		t.Error("constructor retained caller slice")
	}
	cfg.ClusterNodes[0] = "updated"
	if err := b.UpdateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.ClusterNodes[0] = "mutated"
	got := b.GetConfig()
	if got.ClusterNodes[0] != "updated" {
		t.Error("update retained caller slice")
	}
	got.ClusterNodes[0] = "mutated again"
	if b.GetConfig().ClusterNodes[0] != "updated" {
		t.Error("read exposed mutable state")
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.EnableAckSupport = true },
		func(c *Config) { c.EnablePersistence = true; c.PersistencePath = t.TempDir() },
		func(c *Config) { c.EnableTransactions = true },
		func(c *Config) { c.EnableDeadLetterQueue = true; c.DeadLetterTopic = "dlq" },
		func(c *Config) { c.MessageTTL = time.Minute },
		func(c *Config) { c.MaxMemoryUsage = 1 },
	} {
		next := b.GetConfig()
		next.EnableMetrics = false
		change(&next)
		if err := b.UpdateConfig(next); !errors.Is(err, ErrInvalidConfig) || !b.GetConfig().EnableMetrics {
			t.Fatalf("resource change partially applied, err=%v", err)
		}
	}
}

func TestBrokerConcurrentConfigReads(t *testing.T) {
	b, err := NewInProcBroker(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		cfg := DefaultConfig()
		for range 100 {
			cfg.EnableMetrics = !cfg.EnableMetrics
			if err := b.UpdateConfig(cfg); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for range 100 {
		_ = b.GetConfig()
		_ = b.HealthCheck()
		if err := b.Publish(t.Context(), "events", Message{ID: "msg"}); err != nil {
			t.Error(err)
			break
		}
	}
	<-done
}
