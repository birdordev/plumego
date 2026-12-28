package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

func TestMemStoreCanceledOperationsPreserveQueue(t *testing.T) {
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s := NewMemory(DefaultMemConfig())
	now := time.Unix(100, 0)
	task := mq.Task{ID: "one", Topic: "test", TenantID: "tenant", DedupeKey: "order"}
	opts := mq.ReserveOptions{Limit: 1, ConsumerID: "worker", Now: now}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	}
	check(s.Insert(canceled, task))
	if err := s.Insert(ctx, task); err != nil {
		t.Fatal(err)
	}
	_, err := s.Reserve(canceled, opts)
	check(err)
	tasks, err := s.Reserve(ctx, opts)
	if err != nil || len(tasks) != 1 || tasks[0].Attempts != 1 {
		t.Fatalf("reservation %v, %v", tasks, err)
	}
	check(s.ExtendLease(canceled, task.ID, opts.ConsumerID, time.Hour, now))
	check(s.Release(canceled, task.ID, opts.ConsumerID, mq.ReleaseOptions{Now: now}))
	check(s.Ack(canceled, task.ID, opts.ConsumerID, now))
	check(s.MoveToDLQ(canceled, task.ID, opts.ConsumerID, "failed", now))
	_, err = s.Stats(canceled)
	check(err)
	opts.Now = tasks[0].LeaseUntil
	tasks, err = s.Reserve(ctx, opts)
	if err != nil || len(tasks) != 1 || tasks[0].Attempts != 2 {
		t.Fatalf("takeover %v, %v", tasks, err)
	}
	if err = s.MoveToDLQ(ctx, task.ID, opts.ConsumerID, "failed", opts.Now); err != nil {
		t.Fatal(err)
	}
	_, err = s.ReplayDLQ(canceled, ReplayOptions{})
	check(err)
	if got, err := s.Stats(ctx); err != nil || got != (mq.Stats{Dead: 1}) {
		t.Fatalf("stats %+v, %v", got, err)
	}
}

func TestMemStoreDiscardsTerminalDataButRetainsIdentity(t *testing.T) {
	ctx := t.Context()
	s := NewMemory(DefaultMemConfig())
	now := time.Unix(100, 0)
	for _, id := range []string{"done", "expired", "leased", "dead"} {
		task := mq.Task{ID: id, Topic: id, Payload: []byte(id), Meta: map[string]string{"id": id}, TenantID: "a", DedupeKey: id}
		if id == "expired" || id == "leased" {
			task.ExpiresAt = now.Add(time.Second)
		}
		if err := s.Insert(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	opts := mq.ReserveOptions{Topics: []string{"done", "leased", "dead"}, ConsumerID: "first", Now: now, Limit: 3, Lease: time.Second}
	if got, err := s.Reserve(ctx, opts); err != nil || len(got) != 3 {
		t.Fatalf("reserve %d, %v", len(got), err)
	}
	if err := s.Ack(ctx, "done", "first", now); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveToDLQ(ctx, "dead", "first", "failed", now); err != nil {
		t.Fatal(err)
	}
	opts.Now = now.Add(time.Second)
	if got, err := s.Reserve(ctx, opts); err != nil || len(got) != 0 {
		t.Fatalf("expired tasks %v, %v", got, err)
	}
	if stats, err := s.Stats(ctx); err != nil || stats != (mq.Stats{Dead: 1, Expired: 2}) {
		t.Fatalf("stats %+v, %v", stats, err)
	}
	checkRetiredTasks(t, s, now)
	if result, err := s.ReplayDLQ(ctx, ReplayOptions{Now: opts.Now}); err != nil || result.Replayed != 1 {
		t.Fatalf("replay %+v, %v", result, err)
	}
	got, err := s.Reserve(ctx, opts)
	if err != nil || len(got) != 1 || string(got[0].Payload) != "dead" || got[0].Meta["id"] != "dead" {
		t.Fatalf("replayed task %v, %v", got, err)
	}
}

func checkRetiredTasks(t *testing.T, s *MemStore, now time.Time) {
	t.Helper()
	ctx := t.Context()
	for _, id := range []string{"done", "expired", "leased"} {
		if s.tasks[id] != nil {
			t.Errorf("retained terminal record %s", id)
		}
		if err := s.Ack(ctx, id, "first", now); !errors.Is(err, mq.ErrLeaseLost) {
			t.Errorf("stale ack %s: %v", id, err)
		}
		for _, task := range []mq.Task{{ID: id}, {ID: "duplicate", TenantID: "a", DedupeKey: id}} {
			if err := s.Insert(ctx, task); !errors.Is(err, mq.ErrDuplicateTask) {
				t.Errorf("duplicate %s: %v", id, err)
			}
		}
	}
}
