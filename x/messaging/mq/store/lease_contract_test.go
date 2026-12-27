package store

import (
	"errors"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

func TestAcceptanceLeaseDeadline(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	s := NewMemory(MemConfig{})
	task := newTask("one", "orders")
	task.AvailableAt = now
	if err := s.Insert(ctx, task); err != nil {
		t.Fatal(err)
	}
	opts := mq.ReserveOptions{ConsumerID: "worker", Limit: 1, Lease: time.Minute, Now: now}
	a, b := mq.NewTaskQueue(s), mq.NewTaskQueue(s)
	first, err := a.ReserveFenced(ctx, opts)
	if err != nil || len(first) != 1 {
		t.Fatalf("first reservation: %d %v", len(first), err)
	}
	owner := first[0].LeaseOwner
	if err := a.ExtendLease(ctx, task.ID, owner, time.Minute, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	opts.Now = first[0].LeaseUntil
	if got, err := b.ReserveFenced(ctx, opts); err != nil || len(got) != 0 {
		t.Fatalf("stole a renewed lease: %d %v", len(got), err)
	}
	opts.Now = now.Add(90 * time.Second)
	for _, err := range []error{
		a.ExtendLease(ctx, task.ID, owner, time.Minute, opts.Now),
		a.Ack(ctx, task.ID, owner, opts.Now),
		a.Release(ctx, task.ID, owner, mq.ReleaseOptions{Now: opts.Now}),
		a.MoveToDLQ(ctx, task.ID, owner, "failed", opts.Now),
	} {
		if !errors.Is(err, mq.ErrLeaseLost) {
			t.Errorf("expired owner: %v", err)
		}
	}
	next, err := b.ReserveFenced(ctx, opts)
	if err != nil || len(next) != 1 || next[0].LeaseOwner == owner || next[0].Attempts != 2 {
		t.Fatalf("takeover: %d %v", len(next), err)
	}
	if err := a.Ack(ctx, task.ID, owner, now); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("stale owner: %v", err)
	}
	if err := b.Ack(ctx, task.ID, next[0].LeaseOwner, opts.Now); err != nil {
		t.Fatal(err)
	}
}
