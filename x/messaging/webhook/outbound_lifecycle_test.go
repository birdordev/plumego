package webhook

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type stalledLookup struct {
	Store
	entered chan context.Context
	release chan struct{}
}

func (s *stalledLookup) GetDelivery(ctx context.Context, _ string) (Delivery, bool) {
	s.entered <- ctx
	<-s.release
	return Delivery{}, false
}

func TestServiceDrainDoesNotOverlapGenerations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &stalledLookup{Store: NewMemStore(), entered: make(chan context.Context, 1), release: make(chan struct{})}
		cfg := DefaultConfig()
		cfg.Workers = 1
		s := NewService(store, cfg)
		s.Start(t.Context())
		if err := s.enqueue(t.Context(), Task{DeliveryID: "first"}); err != nil {
			t.Fatal(err)
		}
		first := <-store.entered
		s.Stop()
		if !errors.Is(first.Err(), context.Canceled) {
			t.Fatal("worker context survived stop")
		}
		s.Start(t.Context())
		if err := s.enqueue(t.Context(), Task{DeliveryID: "next"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(store.entered) != 0 {
			t.Fatal("overlapping runs")
		}
		close(store.release)
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		s.Start(ctx)
		next := <-store.entered
		cancel()
		synctest.Wait()
		if next.Err() == nil {
			t.Fatal("parent cancellation did not reach worker")
		}
		s.Start(t.Context())
		s.Stop()
	})
}

func TestConcurrentStartStopAndMetrics(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Workers = 2
	s := NewService(NewMemStore(), cfg)
	var group sync.WaitGroup
	for range 64 {
		group.Go(func() {
			s.Start(t.Context())
			if err := s.enqueue(t.Context(), Task{}); err != nil {
				t.Error(err)
			}
		})
		group.Go(func() {
			s.Stop()
			_ = s.Metrics()
		})
	}
	group.Wait()
	s.Stop()
	if s.Metrics().Enqueued != 64 {
		t.Fatal("missing enqueues")
	}
}

func TestSchedulerOverdueTaskAndBlockedStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewQueue(1, BlockWithLimit, time.Hour)
		ds := NewDelayScheduler(q)
		ds.Schedule(time.Now().Add(-time.Second), Task{DeliveryID: "old"})
		ds.Schedule(time.Now(), Task{DeliveryID: "new"})
		done := make(chan struct{})
		go func() { defer close(done); ds.Run(t.Context()) }()
		synctest.Wait()
		ds.Stop()
		ds.Stop()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("blocked enqueue survived stop")
		}
		if len(q.Chan()) != 1 || (<-q.Chan()).DeliveryID != "old" || ds.h.Len() != 1 {
			t.Fatal("unexpected delayed task ownership")
		}
	})
}

type failingReceipt struct{ Store }

func (failingReceipt) UpdateDelivery(context.Context, string, DeliveryPatch) (Delivery, error) {
	return Delivery{}, errors.New("storage unavailable")
}

func TestFailedReceiptCannotReportSuccessOrScheduleRetry(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		defer server.Close()
		cfg := DefaultConfig()
		cfg.AllowPrivateNetwork = true
		store := failingReceipt{NewMemStore()}
		if _, err := store.CreateTarget(t.Context(), Target{ID: "target", URL: server.URL, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateDelivery(t.Context(), Delivery{ID: "item", TargetID: "target", PayloadJSON: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		s := NewService(store, cfg)
		s.handleTask(t.Context(), Task{DeliveryID: "item"})
		if got := s.Metrics(); got != (Metrics{SentFail: 1}) || s.ds.h.Len() != 0 {
			t.Fatalf("status %d, metrics %+v, delayed %d", status, got, s.ds.h.Len())
		}
	}
}

func TestCanceledRequestCannotQueueOrCreateTarget(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := NewService(NewMemStore(), DefaultConfig())
	s.Start(ctx)
	if s.run != nil {
		t.Fatal("started with canceled context")
	}
	for _, policy := range []DropPolicy{DropNewest, FailFast, BlockWithLimit} {
		q := NewQueue(1, policy, time.Hour)
		if err := q.Enqueue(ctx, Task{}); !errors.Is(err, context.Canceled) || len(q.Chan()) != 0 {
			t.Fatalf("enqueue: %v", err)
		}
	}
	if _, err := s.TriggerEvent(ctx, Event{Type: "order"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := s.CreateTarget(ctx, Target{Name: "orders", URL: "https://example.invalid", Secret: "test-only", Events: []string{"order"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDeliveryConfigurationAndCapacity(t *testing.T) {
	if cfg, err := ConfigFromReader(staticValueReader{}); err != nil || cfg != DefaultConfig() {
		t.Fatalf("reader and defaults disagree: %+v %v", cfg, err)
	}
	for _, size := range []int{-1, math.MaxInt} {
		cfg := DefaultConfig()
		cfg.QueueSize = size
		if err := cfg.Validate(); !errors.Is(err, os.ErrInvalid) {
			t.Fatal(err)
		}
		if s := NewService(NewMemStore(), cfg); s.cfg.Enabled || cap(s.queue.ch) != 0 {
			t.Fatal("invalid queue enabled")
		}
		q := NewQueue(size, DropNewest, 0)
		if err := q.Enqueue(t.Context(), Task{}); !errors.Is(err, errQueueClosed) {
			t.Fatal(err)
		}
	}
	t.Setenv("WEBHOOK_WORKERS", strconv.Itoa(math.MaxInt))
	if _, err := ConfigFromReader(envReader{}); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
	if ConfigFromEnv().Enabled {
		t.Fatal("invalid workers enabled")
	}
	t.Setenv("WEBHOOK_WORKERS", "1")
	t.Setenv("WEBHOOK_BACKOFF_BASE_MS", "60")
	t.Setenv("WEBHOOK_BACKOFF_MAX_MS", "30")
	if _, err := ConfigFromReader(envReader{}); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestDelayedQueueOverflowIsReported(t *testing.T) {
	cfg := DefaultConfig()
	cfg.QueueSize = 1
	cfg.DropPolicy = DropNewest
	s := NewService(NewMemStore(), cfg)
	if err := s.enqueue(t.Context(), Task{}); err != nil {
		t.Fatal(err)
	}
	s.ds.Schedule(time.Now(), Task{})
	s.ds.flushDue(t.Context())
	if s.Metrics().Dropped != 1 {
		t.Fatal("delayed overflow not counted")
	}
}
