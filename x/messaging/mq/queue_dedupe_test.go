package mq_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"
)

type faultQueue struct {
	*mqstore.MemStore
	failAcks int
	acks     int
}

func (q *faultQueue) Ack(ctx context.Context, id, owner string, now time.Time) error {
	q.acks++
	if q.acks <= q.failAcks {
		return errors.New("ack unavailable")
	}
	return q.MemStore.Ack(ctx, id, owner, now)
}

type completionProbe struct {
	checks, marks, failChecks int
	failMark                  bool
	completed                 string
}

func (d *completionProbe) IsCompleted(_ context.Context, key string) (bool, error) {
	d.checks++
	if d.checks <= d.failChecks {
		return false, errors.New("lookup unavailable")
	}
	return d.completed == key, nil
}
func (d *completionProbe) MarkCompleted(_ context.Context, key string, _ time.Duration) error {
	d.marks++
	if d.failMark {
		return errors.New("completion unavailable")
	}
	d.completed = key
	return nil
}

type workerCounts struct {
	checks, executions, marks, acks, dedupeErrors, ackErrors int
	dead                                                     int64
}

func TestAcceptanceWorkerCompletionFailures(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		failChecks, failAcks int
		failMark             bool
		want                 workerCounts
	}{
		{"lookup recovery", 1, 0, false, workerCounts{2, 1, 1, 1, 1, 0, 0}},
		{"lookup exhausted", 2, 0, false, workerCounts{2, 0, 0, 0, 2, 0, 1}},
		{"unconfirmed mark", 0, 0, true, workerCounts{1, 1, 1, 0, 1, 0, 1}},
		{"ack redelivery", 0, 2, false, workerCounts{2, 1, 1, 3, 0, 1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := &faultQueue{MemStore: mqstore.NewMemory(mqstore.MemConfig{}), failAcks: tc.failAcks}
				d := &completionProbe{failChecks: tc.failChecks, failMark: tc.failMark}
				got := runCompletionWorker(t, store, d)
				if got != tc.want {
					t.Errorf("got %+v, want %+v", got, tc.want)
				}
			})
		})
	}
}

func runCompletionWorker(t *testing.T, store *faultQueue, d *completionProbe) workerCounts {
	t.Helper()
	q := mq.NewTaskQueue(store)
	if err := q.Enqueue(t.Context(), mq.Task{ID: "job", Topic: "orders"}, mq.EnqueueOptions{MaxAttempts: 2}); err != nil {
		t.Fatal(err)
	}
	var got workerCounts
	receipts := make(map[string]bool)
	worker := mq.NewWorker(q, mq.WorkerConfig{
		Deduper: d, LeaseDuration: time.Second, PollInterval: 100 * time.Millisecond,
		RetryPolicy:     mq.ExponentialBackoff{Base: time.Second},
		DedupeErrorHook: func(context.Context, mq.Task, error) { got.dedupeErrors++ },
		FinalizationErrorHook: func(_ context.Context, _, op string, _ error) {
			if op != "ack" {
				t.Errorf("unexpected operation %s", op)
			}
			got.ackErrors++
		},
	})
	worker.Register("orders", func(_ context.Context, task mq.Task) error {
		got.executions++
		receipts[task.ID] = true
		return nil
	})
	worker.Start(t.Context())
	// Advance virtual time past a retry and an expired lease.
	<-time.After(3 * time.Second)
	if err := worker.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	stats, err := q.Stats(t.Context())
	if err != nil || stats.Queued != 0 || stats.Leased != 0 {
		t.Fatalf("unsettled queue: %+v, %v", stats, err)
	}
	if len(receipts) != min(1, got.executions) || (d.completed != "") != (d.marks > 0 && !d.failMark) {
		t.Fatal("unexpected receipt or completion state")
	}
	got.dead = stats.Dead
	got.acks, got.checks, got.marks = store.acks, d.checks, d.marks
	return got
}

func TestAcceptanceWorkerTenantIsolation(t *testing.T) {
	for _, custom := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			store := mqstore.NewMemory(mqstore.MemConfig{})
			q := mq.NewTaskQueue(store)
			d := &memoryDeduper{}
			d.seen.Store("a:b:c", struct{}{})
			cfg := mq.WorkerConfig{Deduper: d}
			var resolutions int
			if custom {
				cfg.DedupeKeyFunc = func(task mq.Task) string { resolutions++; return task.Meta["key"] }
			}
			tasks := []mq.Task{
				{ID: "first", TenantID: "a:b", DedupeKey: "c"},
				{ID: "second", TenantID: "a", DedupeKey: "b:c"},
				{ID: "third", DedupeKey: "a:b:c"},
				{ID: "fourth", TenantID: "A", DedupeKey: "b:c"},
				{ID: "fifth", TenantID: " a", DedupeKey: "b:c"},
			}
			for _, task := range tasks {
				task.Topic = "orders"
				if custom {
					task.Meta = map[string]string{"key": "shared"}
					task.DedupeKey = ""
				}
				if err := q.Enqueue(t.Context(), task, mq.EnqueueOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			worker := mq.NewWorker(q, cfg)
			seen := map[string]int{}
			worker.Register("orders", func(_ context.Context, task mq.Task) error {
				seen[task.TenantID]++
				if custom {
					task.Meta["key"] = "mutated"
				}
				return nil
			})
			worker.Start(t.Context())
			synctest.Wait()
			if err := worker.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			for _, task := range tasks {
				if seen[task.TenantID] != 1 {
					t.Errorf("custom=%t: task %s missing or repeated", custom, task.ID)
				}
			}
			if custom && resolutions != len(tasks) {
				t.Errorf("resolved %d keys for %d claims", resolutions, len(tasks))
			}
		})
	}
}
