package mq

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type blockedLookup struct{ stalledCompletion }

func (d *blockedLookup) IsCompleted(ctx context.Context, _ string) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func TestWorkerLookupCannotOutliveClaim(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &workerDecisionStore{}
		var lookupErr error
		w := newDecisionWorker(store, t.Context(), WorkerConfig{
			Deduper: &blockedLookup{}, ShutdownTimeout: time.Minute,
			DedupeErrorHook: func(_ context.Context, _ Task, err error) { lookupErr = err },
		}, func(context.Context, Task) error { t.Fatal("executed without lookup"); return nil })
		until := time.Now().Add(time.Second)
		w.handleTask(Task{ID: "one", Topic: "work", LeaseOwner: "first", LeaseUntil: until})
		if !time.Now().Equal(until) || store.outcome != "" || !errors.Is(lookupErr, context.DeadlineExceeded) {
			t.Fatalf("time past lease %v, outcome %q, lookup %v", time.Since(until), store.outcome, lookupErr)
		}
	})
}

type blockedWriteStore struct {
	workerDecisionStore
	operations []string
}

func (s *blockedWriteStore) block(ctx context.Context, op string) error {
	s.operations = append(s.operations, op)
	<-ctx.Done()
	return ctx.Err()
}

func (s *blockedWriteStore) Release(ctx context.Context, _, _ string, _ ReleaseOptions) error {
	return s.block(ctx, "release")
}

func (s *blockedWriteStore) MoveToDLQ(ctx context.Context, _, _, _ string, _ time.Time) error {
	return s.block(ctx, "dlq")
}

func TestWorkerFinalWritesRespectLease(t *testing.T) {
	for _, tc := range []struct {
		name, operation string
		paused          bool
		failure         TaskFailureKind
	}{
		{"retry", "release", false, TaskFailureTransient},
		{"permanent", "dlq", false, TaskFailurePermanent},
		{"paused", "release", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				store := &blockedWriteStore{}
				var reported error
				config := WorkerConfig{ShutdownTimeout: time.Minute, LeaseDuration: 4 * time.Second, LeaseExtendInterval: 2 * time.Second,
					FinalizationErrorHook: func(_ context.Context, _, _ string, err error) { reported = err }}
				if tc.paused {
					config.BeginExecution = func(context.Context, Task) (int, error) { return 0, ErrClaimPaused }
				}
				w := NewWorker(NewTaskQueue(store), normalizeWorkerConfig(config))
				w.runCtx = t.Context()
				w.Register("work", func(context.Context, Task) error {
					if tc.paused {
						t.Fatal("paused claim entered handler")
					}
					<-time.After(3 * time.Second)
					return &TaskFailure{Kind: tc.failure}
				})
				w.handleTask(Task{ID: "one", Topic: "work", LeaseOwner: "first", LeaseUntil: start.Add(time.Second)})
				want := 6 * time.Second
				if tc.paused {
					want = 4 * time.Second
				}
				if len(store.operations) != 1 || store.operations[0] != tc.operation || time.Since(start) != want || !errors.Is(reported, context.DeadlineExceeded) {
					t.Fatalf("operations %v, elapsed %v, reported %v", store.operations, time.Since(start), reported)
				}
			})
		})
	}
}

func TestWorkerStopAfterParentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &workerInflightTestStore{}
		w := NewWorker(NewTaskQueue(store), WorkerConfig{Concurrency: 1, MaxInflight: 2})
		var runs int
		w.Register("test", func(ctx context.Context, _ Task) error { runs++; <-ctx.Done(); return ctx.Err() })
		w.Start(parent)
		synctest.Wait()
		cancel()
		<-w.workersDone
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- w.Stop(t.Context()) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		if runs != 1 || len(store.released) != 2 || store.released[0] == store.released[1] || len(store.acked) != 0 {
			t.Fatalf("runs %d, releases %v, acks %v", runs, store.released, store.acked)
		}
		if len(w.inflightTasks) != 0 || w.inflight.Load() != 0 || len(w.tasksCh) != 0 {
			t.Fatalf("tracked %d, inflight %d, buffered %d", len(w.inflightTasks), w.inflight.Load(), len(w.tasksCh))
		}
	})
}
